package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/systemupdate"
)

const overlayHeader = "# Managed by new-api-updater.\nservices:\n  new-api:\n"

var (
	digestReference = regexp.MustCompile(`^` + "(?:" + regexp.QuoteMeta(systemupdate.Image) + "|" + regexp.QuoteMeta(systemupdate.MirrorImage) + `)@sha256:[0-9a-f]{64}$`)
	imageID         = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

type composeDeployment struct {
	base            string
	overlay         string
	project         string
	snapshotRoot    string
	snapshot        func(context.Context, string, string) error
	docker          func(context.Context, ...string) ([]byte, error)
	published       func(context.Context, string) bool
	ready           func(context.Context, string) bool
	backupAvailable func() bool
	resolveDigest   func(context.Context, string) (string, error)
	sources         systemupdate.Sources
	stage           func(string)
}

func overlayContent(image string) string {
	content := overlayHeader
	if image != "" {
		content += "    image: " + image + "\n"
	}
	return content + fmt.Sprintf(`    environment:
      %s: %s
    volumes:
      - type: bind
        source: %s
        target: %s
        read_only: true
        bind:
          create_host_path: false
`, systemupdate.SocketEnv, systemupdate.SocketPath, systemupdate.HostSocketDirectory, systemupdate.SocketDirectory)
}

func (d composeDeployment) verifyOverlay() error {
	raw, err := os.ReadFile(d.overlay)
	if err != nil {
		return err
	}
	content := string(raw)
	if content == overlayContent("") {
		return nil
	}
	line, _, _ := strings.Cut(strings.TrimPrefix(content, overlayHeader), "\n")
	image, ok := strings.CutPrefix(line, "    image: ")
	if !ok || !digestReference.MatchString(image) || content != overlayContent(image) {
		return errors.New("the Compose override is not managed by new-api-updater")
	}
	return nil
}

func (d composeDeployment) compose(ctx context.Context, args ...string) ([]byte, error) {
	return d.composeWithOverlay(ctx, d.overlay, args...)
}

func (d composeDeployment) composeWithOverlay(ctx context.Context, overlay string, args ...string) ([]byte, error) {
	return d.docker(ctx, append([]string{"compose", "-p", d.project, "-f", d.base, "-f", overlay}, args...)...)
}

func (d composeDeployment) version(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	output, err := d.compose(ctx, "exec", "-T", "new-api", "wget", "-qO-", "http://127.0.0.1:3000/api/status")
	if err != nil {
		return ""
	}
	var status struct {
		Success bool                `json:"success"`
		Data    systemupdate.Target `json:"data"`
	}
	if common.Unmarshal(output, &status) != nil || !status.Success {
		return ""
	}
	return status.Data.Version
}

func (d composeDeployment) waitReady(ctx context.Context, version string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	readyCount := 0
	for {
		if d.version(ctx) == version {
			readyCount++
			if readyCount == 3 {
				return true
			}
		} else {
			readyCount = 0
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

func (d composeDeployment) imageDigest(ctx context.Context, image string) string {
	output, err := d.docker(ctx, "image", "inspect", "--format", "{{json .RepoDigests}}", image)
	var digests []string
	if err != nil || common.Unmarshal(output, &digests) != nil {
		return ""
	}
	for _, digest := range digests {
		if digestReference.MatchString(digest) {
			return digest
		}
	}
	return ""
}

func (d composeDeployment) record(stage string) {
	if d.stage != nil {
		d.stage(stage)
	}
}

func (d composeDeployment) runningDeployment(ctx context.Context) (string, string) {
	ids, err := d.compose(ctx, "ps", "-q", "--status", "running", "new-api")
	active := strings.Fields(string(ids))
	if err != nil || len(active) != 1 {
		return "", ""
	}
	current := d.version(ctx)
	if !systemupdate.ValidVersion(current) {
		return "", ""
	}
	oldID, err := d.docker(ctx, "container", "inspect", "--format", "{{.Image}}", active[0])
	currentID := strings.TrimSpace(string(oldID))
	if err != nil || !imageID.MatchString(currentID) {
		return "", ""
	}
	return current, d.imageDigest(ctx, currentID)
}

func (d composeDeployment) pullRelease(ctx context.Context, target string) string {
	ref := systemupdate.Image + ":" + target
	if d.sources.Registry == "mirror" {
		digest, err := d.resolveDigest(ctx, target)
		if err != nil {
			return ""
		}
		ref = systemupdate.MirrorImage + "@" + digest
	}
	if _, err := d.docker(ctx, "image", "pull", ref); err != nil {
		return ""
	}
	if d.sources.Registry == "mirror" {
		// A reference by digest is already checked by the Docker engine.
		return ref
	}
	return d.imageDigest(ctx, ref)
}

func (d composeDeployment) upgrade(ctx context.Context, target string) string {
	d.record("checking")
	if !d.published(ctx, target) {
		return "release_unavailable"
	}
	current, oldImage := d.runningDeployment(ctx)
	if oldImage == "" || !systemupdate.IsNewer(target, current) || d.verifyOverlay() != nil {
		return "invalid_deployment"
	}
	if d.backupAvailable != nil && !d.backupAvailable() {
		return "backup_failed"
	}
	d.record("pulling")
	nextImage := d.pullRelease(ctx, target)
	if nextImage == "" {
		return "image_unavailable"
	}
	dir, err := d.newBackupDir()
	if err != nil {
		return "configuration_failed"
	}

	candidate := filepath.Join(dir, "target.yml")
	if err := writeAtomic(candidate, []byte(overlayContent(nextImage))); err != nil {
		return "configuration_failed"
	}
	defer os.Remove(candidate)
	if _, err := d.composeWithOverlay(ctx, candidate, "config", "--quiet"); err != nil {
		return "configuration_failed"
	}
	oldOverlay := []byte(overlayContent(oldImage))
	if err := writeAtomic(d.overlay+".previous", oldOverlay); err != nil {
		return "configuration_failed"
	}

	d.record("stopping")
	log.Print("Stopping new-api for the pre-update snapshot")
	if _, err := d.compose(ctx, "stop", "--timeout", "60", "new-api"); err != nil {
		return d.resumeOld(ctx, current, "stop_failed")
	}
	d.record("backing_up")
	snapshot := filepath.Join(dir, "snapshot")
	checksum, err := d.createSnapshot(ctx, snapshot)
	if err != nil || saveBackupRecord(dir, current, oldImage, checksum) != nil {
		return d.resumeOld(ctx, current, "backup_failed")
	}

	d.record("migrating")
	log.Print("Snapshot verified; running target database migrations")
	migration := "new-api-migration-" + filepath.Base(dir)
	if _, err := d.composeWithOverlay(ctx, candidate, "run", "-T", "--rm", "--no-deps",
		"--pull", "never", "--name", migration, "--entrypoint", "/new-api", "new-api", "--migrate-only"); err != nil {
		return d.rollback(ctx, "database migration", migration, current, oldOverlay, snapshot, checksum)
	}
	if err := writeAtomic(d.overlay, []byte(overlayContent(nextImage))); err != nil {
		return d.rollback(ctx, "switching image configuration", migration, current, oldOverlay, snapshot, checksum)
	}
	d.record("starting")
	log.Printf("Starting new-api %s and verifying its readiness", target)
	if !d.startAndCheck(ctx, target) {
		return d.rollback(ctx, "starting or verifying the target version", migration, current, oldOverlay, snapshot, checksum)
	}
	return "succeeded"
}

func (d composeDeployment) startAndCheck(ctx context.Context, version string) bool {
	_, err := d.compose(ctx, "up", "-d", "--no-deps", "--no-build", "--pull", "never", "new-api")
	return err == nil && d.checkReadiness(ctx, version)
}

func (d composeDeployment) checkReadiness(ctx context.Context, version string) bool {
	d.record("health_check")
	return d.ready(ctx, version)
}

// Before migration, the stopped container still has the original database.
func (d composeDeployment) resumeOld(ctx context.Context, version, phase string) string {
	log.Printf("Update stopped before migration (%s). Restarting new-api %s.", phase, version)
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if _, err := d.compose(recovery, "start", "new-api"); err != nil || !d.ready(recovery, version) {
		return "manual_intervention"
	}
	return phase
}

func (d composeDeployment) rollback(ctx context.Context, cause, migration, version string, oldOverlay []byte, snapshot string, checksum [32]byte) string {
	log.Printf("Update failed during %s; attempting to restore new-api %s", cause, version)
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Minute)
	defer cancel()
	d.record("restoring")
	if migration != "" {
		// A timed-out Compose command can leave the migration container running.
		output, err := d.docker(recovery, "container", "ls", "-q", "--filter", "name=^/"+migration+"$")
		if err != nil {
			log.Print("Recovery stopped: could not check the migration container")
			return "manual_intervention"
		}
		for _, id := range strings.Fields(string(output)) {
			if _, err := d.docker(recovery, "container", "stop", "--time", "30", id); err != nil {
				log.Print("Recovery stopped: could not stop the migration container")
				return "manual_intervention"
			}
		}
	}
	if _, err := d.compose(recovery, "stop", "--timeout", "60", "new-api"); err != nil {
		log.Print("Recovery stopped: could not stop the new-api container")
		return "manual_intervention"
	}
	if err := writeAtomic(d.overlay, oldOverlay); err != nil {
		log.Print("Recovery stopped: could not restore the previous Compose override")
		return "manual_intervention"
	}
	if _, err := d.compose(recovery, "config", "--quiet"); err != nil {
		log.Print("Recovery stopped: the previous Compose configuration is invalid")
		return "manual_intervention"
	}
	if err := d.restoreSnapshot(recovery, snapshot, checksum); err != nil {
		log.Print("Recovery stopped: snapshot verification or restoration failed")
		return "manual_intervention"
	}
	if !d.startAndCheck(recovery, version) {
		log.Print("Recovery stopped: the previous new-api version did not become ready")
		return "manual_intervention"
	}
	return "rolled_back"
}
