package controller

import (
	"net/http"
	"os"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/systemupdate"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetSystemUpdateState(c *gin.Context) {
	getSystemUpdateState(c, "/state")
}

func getSystemUpdateState(c *gin.Context, path string) {
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	socket := os.Getenv(systemupdate.SocketEnv)
	if socket == "" {
		common.ApiSuccess(c, systemupdate.State{Phase: "disabled"})
		return
	}
	state, code, err := systemupdate.Request(c.Request.Context(), socket, http.MethodGet, path, nil)
	if err != nil || code != http.StatusOK {
		state = systemupdate.State{Phase: "unavailable"}
	}
	common.ApiSuccess(c, state)
}

// GetSystemUpdatePanel uses the host-owned artifacts and operation history.
func GetSystemUpdatePanel(c *gin.Context) {
	getSystemUpdateState(c, "/panel")
}

func CheckSystemUpdate(c *gin.Context) {
	systemUpdateSourcesRequest(c, http.MethodPost, "/check")
}

func SaveSystemUpdateSources(c *gin.Context) {
	systemUpdateSourcesRequest(c, http.MethodPut, "/source")
}

func systemUpdateSourcesRequest(c *gin.Context, method, path string) {
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var sources systemupdate.Sources
	if common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 512), &sources) != nil || !sources.Valid() {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	socket := os.Getenv(systemupdate.SocketEnv)
	if socket == "" {
		common.ApiErrorT(c, "Host updater is unavailable")
		return
	}
	state, code, err := systemupdate.Request(c.Request.Context(), socket, method, path, &sources)
	switch {
	case err != nil || code != http.StatusOK && code != http.StatusConflict:
		common.ApiErrorT(c, "Host updater is unavailable")
	case code == http.StatusConflict:
		common.ApiErrorT(c, "An update is already running")
	default:
		common.ApiSuccess(c, state)
	}
}

func StartSystemRollback(c *gin.Context) {
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var target systemupdate.BackupTarget
	if common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 512), &target) != nil ||
		!systemupdate.ValidBackupID(target.BackupID) {
		common.ApiErrorT(c, "Backup is unavailable")
		return
	}
	socket := os.Getenv(systemupdate.SocketEnv)
	if socket == "" {
		common.ApiErrorT(c, "Host updater is unavailable")
		return
	}
	binding, err := common.Marshal(target)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{
		Scope: service.VerificationScopeSystemRollback, Context: binding,
	}) == nil {
		return
	}
	state, code, err := systemupdate.Request(c.Request.Context(), socket, http.MethodPost, "/rollback", &target)
	switch {
	case err != nil:
		common.ApiErrorT(c, "Could not confirm the update request. Check update status before retrying.")
	case code == http.StatusNotFound:
		common.ApiErrorT(c, "Backup is unavailable")
	case code == http.StatusConflict:
		common.ApiErrorT(c, "An update is already running")
	case code != http.StatusAccepted:
		common.ApiErrorT(c, "Host updater is unavailable")
	default:
		common.ApiSuccess(c, state)
	}
}

func StartSystemUpdate(c *gin.Context) {
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var target systemupdate.Target
	if common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 512), &target) != nil ||
		!systemupdate.IsNewer(target.Version, common.Version) {
		common.ApiErrorT(c, "Select a newer stable version")
		return
	}
	socket := os.Getenv(systemupdate.SocketEnv)
	if socket == "" {
		common.ApiErrorT(c, "Host updater is unavailable")
		return
	}
	binding, err := common.Marshal(target)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{
		Scope: service.VerificationScopeSystemUpdate, Context: binding,
	}) == nil {
		return
	}
	state, code, err := systemupdate.Request(c.Request.Context(), socket, http.MethodPost, "/update", &target)
	switch {
	case err != nil:
		common.ApiErrorT(c, "Could not confirm the update request. Check update status before retrying.")
	case code == http.StatusConflict:
		common.ApiErrorT(c, "An update is already running")
	case code != http.StatusAccepted:
		common.ApiErrorT(c, "Host updater is unavailable")
	default:
		common.ApiSuccess(c, state)
	}
}
