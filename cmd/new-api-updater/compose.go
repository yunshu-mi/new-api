package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/systemupdate"
)

const overlayHeader = "# Managed by new-api-updater.\nservices:\n  new-api:\n"

var digestReference = regexp.MustCompile(`^` + regexp.QuoteMeta(systemupdate.Image) + `@sha256:[0-9a-f]{64}$`)

type composeDeployment struct {
	base      string
	overlay   string
	project   string
	backup    func(context.Context) error
	docker    func(context.Context, ...string) ([]byte, error)
	published func(context.Context, string) bool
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
	return d.docker(ctx, append([]string{"compose", "-p", d.project, "-f", d.base, "-f", d.overlay}, args...)...)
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

func (d composeDeployment) upgrade(ctx context.Context, target string) string {
	if !d.published(ctx, target) {
		return "release_unavailable"
	}
	ids, err := d.compose(ctx, "ps", "-q", "--status", "running", "new-api")
	if err != nil || len(strings.Fields(string(ids))) != 1 || !systemupdate.IsNewer(target, d.version(ctx)) {
		return "invalid_deployment"
	}
	versionImage := systemupdate.Image + ":" + target
	if _, err := d.docker(ctx, "image", "pull", versionImage); err != nil {
		return "image_unavailable"
	}
	output, err := d.docker(ctx, "image", "inspect", "--format", "{{json .RepoDigests}}", versionImage)
	if err != nil {
		return "image_unavailable"
	}
	var digests []string
	if common.Unmarshal(output, &digests) != nil {
		return "image_unavailable"
	}
	var image string
	for _, digest := range digests {
		if digestReference.MatchString(digest) {
			image = digest
			break
		}
	}
	if image == "" {
		return "image_unavailable"
	}

	if err := d.backup(ctx); err != nil {
		return "backup_failed"
	}
	if err := d.verifyOverlay(); err != nil {
		return "invalid_deployment"
	}
	previous, err := os.ReadFile(d.overlay)
	if err != nil || writeAtomic(d.overlay+".previous", previous) != nil {
		return "configuration_failed"
	}
	if err := writeAtomic(d.overlay, []byte(overlayContent(image))); err != nil {
		return "configuration_failed"
	}
	if _, err := d.compose(ctx, "config", "--quiet"); err != nil {
		if err := writeAtomic(d.overlay, previous); err != nil {
			return "interrupted"
		}
		return "configuration_failed"
	}
	if _, err := d.compose(ctx, "up", "-d", "--no-deps", "--no-build", "--pull", "never", "new-api"); err != nil {
		return "startup_failed"
	}
	check, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		if d.version(check) == target {
			return "succeeded"
		}
		select {
		case <-check.Done():
			return "health_failed"
		case <-ticker.C:
		}
	}
}
