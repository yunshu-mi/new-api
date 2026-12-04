package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/systemupdate"
)

const officialReleaseURL = "https://api.github.com/repos/" + systemupdate.Repository + "/releases/latest"

const imageIndexMediaTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json"

type releaseInfo struct {
	Tag         string `json:"tag_name"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
}

var canonicalDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

var sourceHTTP = &http.Client{
	Timeout:       7 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func fetchRelease(ctx context.Context, source string) (releaseInfo, bool) {
	url := officialReleaseURL
	if source == "proxy" {
		url = "https://gh-proxy.com/" + url
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return releaseInfo{}, false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	response, err := sourceHTTP.Do(req)
	if err != nil {
		return releaseInfo{}, false
	}
	defer response.Body.Close()
	var release releaseInfo
	valid := response.StatusCode == http.StatusOK &&
		common.DecodeJson(io.LimitReader(response.Body, 1<<20), &release) == nil &&
		systemupdate.ValidVersion(release.Tag) && !release.Draft && !release.Prerelease && release.PublishedAt != ""
	return release, valid
}

func isPublishedRelease(ctx context.Context, target string) bool {
	release, ok := fetchRelease(ctx, "direct")
	return ok && release.Tag == target
}

// Resolve tags with GHCR itself. An accelerator may serve this exact digest but
// cannot choose what a release tag points to.
func ghcrDigest(ctx context.Context, version string) (string, error) {
	if !systemupdate.ValidVersion(version) {
		return "", errors.New("invalid release tag")
	}
	tokenURL := "https://ghcr.io/token?service=ghcr.io&scope=repository%3A" + systemupdate.Repository + "%3Apull"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
	if err != nil {
		return "", err
	}
	response, err := sourceHTTP.Do(req)
	if err != nil {
		return "", err
	}
	var auth struct{ Token string }
	decodeErr := common.DecodeJson(io.LimitReader(response.Body, 8192), &auth)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || decodeErr != nil || auth.Token == "" {
		return "", errors.New("could not obtain a GHCR pull token")
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet,
		"https://ghcr.io/v2/"+systemupdate.Repository+"/manifests/"+version, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+auth.Token)
	req.Header.Set("Accept", imageIndexMediaTypes)
	response, err = sourceHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	digest := response.Header.Get("Docker-Content-Digest")
	var index struct {
		Manifests []struct {
			Platform struct {
				OS           string
				Architecture string
			}
		}
	}
	if response.StatusCode != http.StatusOK || !canonicalDigest.MatchString(digest) ||
		common.DecodeJson(io.LimitReader(response.Body, 512<<10), &index) != nil {
		return "", errors.New("could not resolve the release image digest")
	}
	for _, manifest := range index.Manifests {
		if manifest.Platform.OS == "linux" && manifest.Platform.Architecture == runtime.GOARCH {
			return digest, nil
		}
	}
	return "", errors.New("release image does not support the host architecture")
}

func (d composeDeployment) preflight(ctx context.Context, sources systemupdate.Sources) systemupdate.Preflight {
	result := systemupdate.Preflight{Sources: sources}
	result.Checks = append(result.Checks, systemupdate.Check{Name: "updater", Passed: true})
	current, oldImage := d.runningDeployment(ctx)
	result.Current = current
	ready := oldImage != "" && d.verifyOverlay() == nil
	if ready {
		_, err := d.compose(ctx, "config", "--quiet")
		ready = err == nil
	}
	result.Checks = append(result.Checks, systemupdate.Check{Name: "deployment", Passed: ready})
	backupOK := d.backupAvailable()
	result.Checks = append(result.Checks, systemupdate.Check{Name: "backup", Passed: backupOK})
	release, releaseOK := fetchRelease(ctx, sources.GitHub)
	result.Checks = append(result.Checks, systemupdate.Check{Name: "release", Passed: releaseOK})
	if !releaseOK {
		return result
	}
	result.Latest, result.PublishedAt = release.Tag, release.PublishedAt
	if sources.GitHub == "proxy" {
		official := d.published(ctx, release.Tag)
		result.Checks = append(result.Checks, systemupdate.Check{Name: "official_release", Passed: official})
		releaseOK = official
	}
	digest, digestErr := d.resolveDigest(ctx, release.Tag)
	imageOK := digestErr == nil
	if imageOK && sources.Registry == "mirror" {
		_, err := d.docker(ctx, "manifest", "inspect", systemupdate.MirrorImage+"@"+digest)
		imageOK = err == nil
	}
	result.Checks = append(result.Checks, systemupdate.Check{Name: "image", Passed: imageOK})
	result.CanInstall = ready && backupOK && releaseOK && imageOK &&
		systemupdate.IsNewer(release.Tag, result.Current)
	return result
}
