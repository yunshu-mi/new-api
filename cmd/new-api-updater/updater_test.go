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

func TestComposeUpgradeBacksUpBeforeUsingPinnedImage(t *testing.T) {
	const previous = "v1.0"
	const target = "v1.1"
	pinned := systemupdate.Image + "@sha256:" + strings.Repeat("a", 64)
	for _, test := range []struct {
		name        string
		backupError error
		want        string
	}{
		{name: "success", want: "succeeded"},
		{name: "backup failure", backupError: errors.New("backup failed"), want: "backup_failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			overlay := filepath.Join(t.TempDir(), "compose.new-api-updater.yml")
			require.NoError(t, os.WriteFile(overlay, []byte(overlayContent("")), 0600))
			var events []string
			runningVersion := previous
			deployment := composeDeployment{
				base: "compose.yml", project: "existing", overlay: overlay,
				published: func(_ context.Context, version string) bool { return version == target },
				backup: func(context.Context) error {
					events = append(events, "backup")
					return test.backupError
				},
				docker: func(_ context.Context, args ...string) ([]byte, error) {
					if slices.Equal(args, []string{"image", "pull", systemupdate.Image + ":" + target}) {
						events = append(events, "pull")
						return nil, nil
					}
					if args[0] == "image" && args[1] == "inspect" {
						return []byte(`["` + pinned + `"]`), nil
					}
					require.Equal(t, []string{"compose", "-p", "existing", "-f", "compose.yml", "-f", overlay}, args[:7])
					switch args[7] {
					case "ps":
						return []byte("container-id"), nil
					case "exec":
						return []byte(`{"success":true,"data":{"version":"` + runningVersion + `"}}`), nil
					case "config":
						return nil, nil
					case "up":
						assert.Equal(t, []string{"-d", "--no-deps", "--no-build", "--pull", "never", "new-api"}, args[8:])
						persisted, err := os.ReadFile(overlay)
						require.NoError(t, err)
						assert.Contains(t, string(persisted), "image: "+pinned)
						events = append(events, "up")
						runningVersion = target
						return nil, nil
					default:
						t.Fatalf("unexpected docker arguments: %v", args)
						return nil, nil
					}
				},
			}
			assert.Equal(t, test.want, deployment.upgrade(t.Context(), target))
			if test.backupError == nil {
				assert.Equal(t, []string{"pull", "backup", "up"}, events)
				snapshot, err := os.ReadFile(overlay + ".previous")
				require.NoError(t, err)
				assert.Equal(t, overlayContent(""), string(snapshot))
			} else {
				assert.Equal(t, []string{"pull", "backup"}, events)
				persisted, err := os.ReadFile(overlay)
				require.NoError(t, err)
				assert.Equal(t, overlayContent(""), string(persisted))
			}
		})
	}
}

func TestAgentRejectsRequestsWhilePreviousUpdateNeedsRecovery(t *testing.T) {
	for phase, code := range map[string]int{"running": http.StatusConflict, "health_failed": http.StatusPreconditionFailed, "interrupted": http.StatusPreconditionFailed} {
		t.Run(phase, func(t *testing.T) {
			a := &agent{state: systemupdate.State{Phase: phase, Version: "v1.1"}}
			request := httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(`{"version":"v1.2"}`))
			response := httptest.NewRecorder()
			a.routes(t.Context()).ServeHTTP(response, request)
			assert.Equal(t, code, response.Code)
		})
	}
}
