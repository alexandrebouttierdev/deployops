package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type platformResponse struct {
	Exposure string `json:"exposure"`
}

// platformInfo describes the installation to the interface: behind
// Cloudflare Tunnel, domains are created without certificate (ADR-016).
func platformInfo(exposure string) gin.HandlerFunc {
	if exposure == "" {
		exposure = "direct"
	}
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, platformResponse{Exposure: exposure})
	}
}
