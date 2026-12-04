package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/systemupdate"
)

type agent struct {
	mu        sync.Mutex
	state     systemupdate.State
	statePath string
	upgrade   func(context.Context, string) string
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
		overlay:      filepath.Join(projectDirectory, "compose.new-api-updater.yml"),
		snapshotRoot: filepath.Join(filepath.Dir(systemupdate.HostSocketDirectory), "backups"),
		published:    isPublishedRelease,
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
	if info, err := os.Stat(*backup); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 {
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
		state:     systemupdate.State{Phase: "idle"},
		statePath: deployment.overlay + ".state",
		upgrade:   deployment.upgrade,
	}
	if raw, err := os.ReadFile(updater.statePath); err == nil {
		if err := common.Unmarshal(raw, &updater.state); err != nil {
			return err
		}
		if updater.state.Phase == "running" {
			if err := updater.saveState(systemupdate.State{Phase: "interrupted", Version: updater.state.Version}); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	server := &http.Server{Handler: updater.routes(ctx), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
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
	mux.HandleFunc("POST /update", func(w http.ResponseWriter, r *http.Request) {
		var target systemupdate.Target
		if common.DecodeJson(http.MaxBytesReader(w, r.Body, 512), &target) != nil || !systemupdate.ValidVersion(target.Version) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.state.Phase == "running" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		if a.state.Phase == "startup_failed" || a.state.Phase == "health_failed" || a.state.Phase == "interrupted" || a.state.Phase == "manual_intervention" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		state := systemupdate.State{Phase: "running", Version: target.Version}
		if err := a.saveState(state); err != nil {
			log.Print("Could not persist update request")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		go a.install(lifetime, target.Version)
		writeState(w, http.StatusAccepted, state)
	})
	return mux
}

func (a *agent) install(lifetime context.Context, version string) {
	ctx, cancel := context.WithTimeout(lifetime, 45*time.Minute)
	defer cancel()
	phase := a.upgrade(ctx, version)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.saveState(systemupdate.State{Phase: phase, Version: version}); err != nil {
		a.state.Phase = "interrupted"
		log.Print("Could not persist update result")
	}
	log.Printf("Update %s: %s", version, a.state.Phase)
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

func isPublishedRelease(ctx context.Context, target string) bool {
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.github.com/repos/"+systemupdate.Repository+"/releases/latest", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	response, err := client.Do(req)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	var release struct {
		Tag         string `json:"tag_name"`
		Draft       bool   `json:"draft"`
		Prerelease  bool   `json:"prerelease"`
		PublishedAt string `json:"published_at"`
	}
	return response.StatusCode == http.StatusOK &&
		common.DecodeJson(io.LimitReader(response.Body, 1<<20), &release) == nil &&
		release.Tag == target && !release.Draft && !release.Prerelease && release.PublishedAt != ""
}
