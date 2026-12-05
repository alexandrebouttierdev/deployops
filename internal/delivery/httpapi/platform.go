package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type platformResponse struct {
	Exposure string `json:"exposure"`
}

// platformInfo describes the installation to the interface: behind
// Cloudflare Tunnel (ADR-016) or on the local network (ADR-017), domains are
// created without certificate.
func platformInfo(exposure string) gin.HandlerFunc {
	if exposure == "" {
		exposure = "direct"
	}
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, platformResponse{Exposure: exposure})
	}
}
