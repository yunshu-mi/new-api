package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/systemupdate"
)

type agent struct {
	mu         sync.Mutex
	state      systemupdate.State
	statePath  string
	deployment composeDeployment
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	base := flag.String("compose", "", "Path to the existing Compose file")
	project := flag.String("project", "", "Name of the existing Compose project")
	backup := flag.String("backup", "", "Absolute path to the host snapshot executable (backup, verify, restore)")
	initOverlay := flag.Bool("init", false, "Create the Compose override without starting the updater")
	flag.Parse()

	if !filepath.IsAbs(*base) || *project == "" {
		return errors.New("set -compose to an absolute path and -project to the existing Compose project name")
	}
	if _, err := os.Stat(*base); err != nil {
		return err
	}
	projectDirectory := filepath.Dir(*base)
	deployment := composeDeployment{
		base: *base, project: *project,
		overlay:       filepath.Join(projectDirectory, "compose.new-api-updater.yml"),
		snapshotRoot:  filepath.Join(filepath.Dir(systemupdate.HostSocketDirectory), "backups"),
		published:     isPublishedRelease,
		resolveDigest: ghcrDigest,
		backupAvailable: func() bool {
			info, err := os.Stat(*backup)
			return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0100 != 0
		},
		docker: func(ctx context.Context, args ...string) ([]byte, error) {
			command := exec.CommandContext(ctx, "docker", args...)
			command.Dir = projectDirectory
			return command.Output()
		},
		snapshot: func(ctx context.Context, action, path string) error {
			command := exec.CommandContext(ctx, *backup, action, path)
			command.Dir = projectDirectory
			command.Env = append(command.Environ(),
				"NEW_API_COMPOSE_FILE="+*base,
				"NEW_API_COMPOSE_PROJECT="+*project,
				"NEW_API_COMPOSE_OVERRIDE="+filepath.Join(projectDirectory, "compose.new-api-updater.yml"),
			)
			return command.Run()
		},
	}
	deployment.ready = deployment.waitReady
	if *initOverlay {
		file, err := os.OpenFile(deployment.overlay, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = file.WriteString(overlayContent(""))
		return err
	}
	if !filepath.IsAbs(*backup) {
		return errors.New("set -backup to an absolute path to the host backup executable")
	}
	if !deployment.backupAvailable() {
		return errors.New("the host backup executable is unavailable")
	}
	if err := deployment.verifyOverlay(); err != nil {
		return err
	}
	if err := os.MkdirAll(systemupdate.HostSocketDirectory, 0700); err != nil {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: systemupdate.HostSocketPath, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.Chmod(systemupdate.HostSocketPath, 0600); err != nil {
		return err
	}

	updater := &agent{
		state:      systemupdate.State{Phase: "idle"},
		statePath:  deployment.overlay + ".state",
		deployment: deployment,
	}
	if raw, err := os.ReadFile(updater.statePath); err == nil {
		if err := common.Unmarshal(raw, &updater.state); err != nil {
			return err
		}
		if updater.state.Phase == "running" {
			interrupted := updater.state
			interrupted.Phase = "interrupted"
			interrupted.Events = append(interrupted.Events, systemupdate.Event{Stage: "interrupted", At: time.Now().Unix(), Sequence: len(interrupted.Events) + 1})
			if err := updater.saveState(interrupted); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	server := &http.Server{Handler: updater.routes(ctx), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 25 * time.Second}
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	log.Print("Compose updater ready")
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (a *agent) routes(lifetime context.Context) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		writeState(w, http.StatusOK, a.state)
	})
	mux.HandleFunc("GET /panel", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		state := a.state
		state.Events = slices.Clone(state.Events)
		sources := a.sources()
		a.mu.Unlock()
		state.Sources = &sources
		state.Backups = a.deployment.listBackups()
		writeState(w, http.StatusOK, state)
	})
	mux.HandleFunc("PUT /source", func(w http.ResponseWriter, r *http.Request) {
		var sources systemupdate.Sources
		if common.DecodeJson(http.MaxBytesReader(w, r.Body, 512), &sources) != nil || !sources.Valid() {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.state.Phase == "running" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		state := a.state
		state.Sources = &sources
		if err := a.saveState(state); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		state.Backups = a.deployment.listBackups()
		writeState(w, http.StatusOK, state)
	})
	mux.HandleFunc("POST /check", func(w http.ResponseWriter, r *http.Request) {
		var sources systemupdate.Sources
		if common.DecodeJson(http.MaxBytesReader(w, r.Body, 512), &sources) != nil || !sources.Valid() {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		state := a.state
		state.Events = slices.Clone(state.Events)
		a.mu.Unlock()
		if state.Phase == "running" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		result := a.deployment.preflight(ctx, sources)
		state.Preflight = &result
		writeState(w, http.StatusOK, state)
	})
	mux.HandleFunc("POST /update", func(w http.ResponseWriter, r *http.Request) {
		var target systemupdate.Target
		if common.DecodeJson(http.MaxBytesReader(w, r.Body, 512), &target) != nil || !systemupdate.ValidVersion(target.Version) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.queueOperation(w, lifetime, "update", target.Version)
	})
	mux.HandleFunc("POST /rollback", func(w http.ResponseWriter, r *http.Request) {
		var target systemupdate.BackupTarget
		if common.DecodeJson(http.MaxBytesReader(w, r.Body, 512), &target) != nil || !systemupdate.ValidBackupID(target.BackupID) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.queueOperation(w, lifetime, "rollback", target.BackupID)
	})
	return mux
}

func (a *agent) sources() systemupdate.Sources {
	if a.state.Sources != nil && a.state.Sources.Valid() {
		return *a.state.Sources
	}
	return systemupdate.DefaultSources()
}

func (a *agent) queueOperation(w http.ResponseWriter, lifetime context.Context, operation, target string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.Phase == "running" {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if systemupdate.RequiresRecovery(a.state.Phase) {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	version := target
	if operation == "rollback" {
		backup, err := a.deployment.readBackup(target)
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		version = backup.Version
	}
	sources := a.sources()
	state := systemupdate.State{
		Phase: "running", Version: version, Operation: operation, Sources: &sources,
		Events: []systemupdate.Event{{Stage: "queued", At: time.Now().Unix(), Sequence: 1}},
	}
	if err := a.saveState(state); err != nil {
		log.Print("Could not persist update request")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	deployment := a.deployment
	deployment.sources = sources
	deployment.stage = a.record
	go a.execute(lifetime, deployment, operation, target)
	writeState(w, http.StatusAccepted, state)
}

func (a *agent) record(stage string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	state := a.state
	state.Events = append(state.Events, systemupdate.Event{Stage: stage, At: time.Now().Unix(), Sequence: len(state.Events) + 1})
	if err := a.saveState(state); err != nil {
		log.Print("Could not persist update progress")
	}
}

func (a *agent) execute(lifetime context.Context, deployment composeDeployment, operation, target string) {
	ctx, cancel := context.WithTimeout(lifetime, 45*time.Minute)
	defer cancel()
	var phase string
	if operation == "rollback" {
		phase = deployment.restoreBackup(ctx, target)
	} else {
		phase = deployment.upgrade(ctx, target)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	state := a.state
	state.Phase = phase
	state.Events = append(state.Events, systemupdate.Event{Stage: phase, At: time.Now().Unix(), Sequence: len(state.Events) + 1})
	if err := a.saveState(state); err != nil {
		a.state.Phase = "interrupted"
		log.Print("Could not persist update result")
	}
	log.Printf("Operation %s for %s: %s", operation, state.Version, a.state.Phase)
}

func (a *agent) saveState(state systemupdate.State) error {
	payload, err := common.Marshal(state)
	if err != nil {
		return err
	}
	if err := writeAtomic(a.statePath, payload); err != nil {
		return err
	}
	a.state = state
	return nil
}

func writeState(w http.ResponseWriter, code int, state systemupdate.State) {
	payload, err := common.Marshal(state)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(payload)
}

func writeAtomic(path string, payload []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".new-api-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(payload)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
