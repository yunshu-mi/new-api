package systemupdate

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	Repository          = "yunshu-mi/new-api"
	Image               = "ghcr.io/" + Repository
	MirrorImage         = "ghcr.nju.edu.cn/" + Repository
	SocketEnv           = "NEW_API_UPDATER_SOCKET"
	SocketDirectory     = "/run/new-api-updater"
	SocketPath          = SocketDirectory + "/updater.sock"
	HostSocketDirectory = "/var/lib/new-api-updater/socket"
	HostSocketPath      = HostSocketDirectory + "/updater.sock"
)

var versionTag = regexp.MustCompile(`^v[0-9]+(?:\.[0-9]+)+$`)

type Target struct {
	Version string `json:"version"`
}

type Sources struct {
	GitHub   string `json:"github"`
	Registry string `json:"registry"`
}

func DefaultSources() Sources {
	return Sources{GitHub: "direct", Registry: "direct"}
}

func (s Sources) Valid() bool {
	return (s.GitHub == "direct" || s.GitHub == "proxy") &&
		(s.Registry == "direct" || s.Registry == "mirror")
}

type BackupTarget struct {
	BackupID string `json:"backup_id"`
}

var backupID = regexp.MustCompile(`^backup-[0-9]{8}T[0-9]{6}Z-[0-9]{1,10}$`)

func ValidBackupID(id string) bool {
	return backupID.MatchString(id)
}

type Backup struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	CreatedAt int64  `json:"created_at"`
}

type Event struct {
	Stage    string `json:"stage"`
	At       int64  `json:"at"`
	Sequence int    `json:"sequence"`
}

type Check struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
}

type Preflight struct {
	Sources     Sources `json:"sources"`
	Current     string  `json:"current,omitempty"`
	Latest      string  `json:"latest,omitempty"`
	PublishedAt string  `json:"published_at,omitempty"`
	Checks      []Check `json:"checks"`
	CanInstall  bool    `json:"can_install"`
}

type State struct {
	Phase     string     `json:"phase"`
	Version   string     `json:"version,omitempty"`
	Operation string     `json:"operation,omitempty"`
	Sources   *Sources   `json:"sources,omitempty"`
	Events    []Event    `json:"events,omitempty"`
	Backups   []Backup   `json:"backups,omitempty"`
	Preflight *Preflight `json:"preflight,omitempty"`
}

func RequiresRecovery(phase string) bool {
	switch phase {
	case "startup_failed", "health_failed", "interrupted", "manual_intervention":
		return true
	default:
		return false
	}
}

func ValidVersion(version string) bool {
	return len(version) <= 128 && versionTag.MatchString(version) &&
		strings.Trim(version[1:], "0.") != ""
}

func IsNewer(target, current string) bool {
	if !ValidVersion(target) || !ValidVersion(current) {
		return false
	}
	left := strings.Split(target[1:], ".")
	right := strings.Split(current[1:], ".")
	size := max(len(left), len(right))
	left = append(left, make([]string, size-len(left))...)
	right = append(right, make([]string, size-len(right))...)
	for i := range size {
		a, b := strings.TrimLeft(left[i], "0"), strings.TrimLeft(right[i], "0")
		if len(a) != len(b) {
			return len(a) > len(b)
		}
		if a != b {
			return a > b
		}
	}
	return false
}

// Request sends one operation to the local update agent. The agent has no TCP listener.
func Request(ctx context.Context, socket, method, path string, target any) (State, int, error) {
	var body io.Reader
	if target != nil {
		payload, err := common.Marshal(target)
		if err != nil {
			return State{}, 0, err
		}
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://updater"+path, body)
	if err != nil {
		return State{}, 0, err
	}
	if target != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	timeout := 3 * time.Second
	if path == "/check" {
		timeout = 24 * time.Second
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(req)
	if err != nil {
		return State{}, 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusAccepted {
		return State{}, response.StatusCode, nil
	}
	var state State
	if err := common.DecodeJson(io.LimitReader(response.Body, 32<<10), &state); err != nil {
		return State{}, 0, fmt.Errorf("invalid updater response: %w", err)
	}
	return state, response.StatusCode, nil
}
