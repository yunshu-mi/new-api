package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/internal/systemupdate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComposeUpgradeAndRollback(t *testing.T) {
	const previous = "v1.0"
	const target = "v1.1"
	oldID := "sha256:" + strings.Repeat("a", 64)
	oldImage := systemupdate.Image + "@" + oldID
	nextImage := systemupdate.Image + "@sha256:" + strings.Repeat("b", 64)
	for _, test := range []struct {
		name, failure, phase string
		events               []string
	}{
		{"success", "", "succeeded", []string{"pull", "stop", "backup", "verify", "migrate", "up " + target}},
		{"backup failure", "backup", "backup_failed", []string{"pull", "stop", "backup", "start old"}},
		{"invalid backup", "verify", "backup_failed", []string{"pull", "stop", "backup", "verify", "start old"}},
		{"migration failure", "migrate", "rolled_back", []string{"pull", "stop", "backup", "verify", "migrate", "stop migration", "stop", "verify", "restore", "up " + previous}},
		{"health failure", "health", "rolled_back", []string{"pull", "stop", "backup", "verify", "migrate", "up " + target, "stop", "verify", "restore", "up " + previous}},
		{"damaged snapshot", "tamper", "manual_intervention", []string{"pull", "stop", "backup", "verify", "migrate", "stop migration", "stop"}},
		{"restore failure", "restore", "manual_intervention", []string{"pull", "stop", "backup", "verify", "migrate", "stop migration", "stop", "verify", "restore"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			overlay := filepath.Join(dir, "compose.new-api-updater.yml")
			require.NoError(t, os.WriteFile(overlay, []byte(overlayContent("")), 0600))
			var events []string
			var completedSnapshot string
			var migrationRunning bool
			failure := errors.New("fixture failure")
			deployment := composeDeployment{
				base: "compose.yml", project: "existing", overlay: overlay, snapshotRoot: filepath.Join(dir, "backups"),
				published: func(_ context.Context, version string) bool { return version == target },
				ready:     func(_ context.Context, version string) bool { return test.failure != "health" || version != target },
				snapshot: func(_ context.Context, action, path string) error {
					events = append(events, action)
					if test.failure == action {
						return failure
					}
					if action == "backup" {
						completedSnapshot = strings.TrimSuffix(path, ".partial")
						return os.WriteFile(path, []byte("recoverable fixture"), 0600)
					}
					snapshot, err := os.ReadFile(path)
					require.NoError(t, err)
					assert.Equal(t, "recoverable fixture", string(snapshot))
					return nil
				},
				docker: func(_ context.Context, args ...string) ([]byte, error) {
					switch args[0] {
					case "image":
						if args[1] == "pull" {
							require.Equal(t, systemupdate.Image+":"+target, args[2])
							events = append(events, "pull")
							return nil, nil
						}
						if args[len(args)-1] == oldID {
							return []byte(`["` + oldImage + `"]`), nil
						}
						require.Equal(t, systemupdate.Image+":"+target, args[len(args)-1])
						return []byte(`["` + nextImage + `"]`), nil
					case "container":
						switch args[1] {
						case "inspect":
							require.Equal(t, "active-container-id", args[len(args)-1])
							return []byte(oldID), nil
						case "ls":
							if migrationRunning {
								return []byte("migration-id"), nil
							}
						case "stop":
							require.Equal(t, "migration-id", args[len(args)-1])
							migrationRunning = false
							events = append(events, "stop migration")
						}
						return nil, nil
					}
					require.Equal(t, []string{"compose", "-p", "existing", "-f", "compose.yml", "-f"}, args[:6])
					switch args[7] {
					case "ps":
						return []byte("active-container-id"), nil
					case "exec":
						return []byte(`{"success":true,"data":{"version":"` + previous + `"}}`), nil
					case "config":
						return nil, nil
					case "stop":
						events = append(events, "stop")
						return nil, nil
					case "start":
						events = append(events, "start old")
						return nil, nil
					case "run":
						assert.Equal(t, []string{"--entrypoint", "/new-api", "new-api", "--migrate-only"}, args[len(args)-4:])
						assert.True(t, slices.Contains(args, "--no-deps"))
						actualOverlay, err := os.ReadFile(args[6])
						require.NoError(t, err)
						assert.Contains(t, string(actualOverlay), "image: "+nextImage)
						events = append(events, "migrate")
						if test.failure == "tamper" {
							require.NoError(t, os.WriteFile(completedSnapshot, []byte("damaged"), 0600))
						}
						if test.failure == "migrate" || test.failure == "restore" || test.failure == "tamper" {
							migrationRunning = true
							return nil, failure
						}
						return nil, nil
					case "up":
						require.Equal(t, []string{"-d", "--no-deps", "--no-build", "--pull", "never", "new-api"}, args[8:])
						actualOverlay, err := os.ReadFile(overlay)
						require.NoError(t, err)
						pinned := previous
						if strings.Contains(string(actualOverlay), nextImage) {
							pinned = target
						} else {
							assert.Contains(t, string(actualOverlay), oldImage)
						}
						events = append(events, "up "+pinned)
						return nil, nil
					default:
						t.Fatalf("unexpected docker arguments: %v", args)
						return nil, nil
					}
				},
			}
			assert.Equal(t, test.phase, deployment.upgrade(t.Context(), target))
			assert.Equal(t, test.events, events)
			saved, err := os.ReadFile(overlay + ".previous")
			require.NoError(t, err)
			assert.Equal(t, overlayContent(oldImage), string(saved))
		})
	}
}

func TestAgentRejectsRequestsWhilePreviousUpdateNeedsRecovery(t *testing.T) {
	for phase, code := range map[string]int{"running": http.StatusConflict, "manual_intervention": http.StatusPreconditionFailed, "interrupted": http.StatusPreconditionFailed} {
		t.Run(phase, func(t *testing.T) {
			a := &agent{state: systemupdate.State{Phase: phase, Version: "v1.1"}}
			request := httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(`{"version":"v1.2"}`))
			response := httptest.NewRecorder()
			a.routes(t.Context()).ServeHTTP(response, request)
			assert.Equal(t, code, response.Code)
		})
	}
}
