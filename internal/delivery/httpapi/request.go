package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"

	"deployops/internal/domain/apperror"
)

// maxBodyBytes bounds JSON request bodies of the API.
const maxBodyBytes = 1 << 20

// apiGuard protects /api/v1 routes:
//   - rejects cross-origin state-changing browser requests (CSRF, ADR-004);
//   - requires application/json for unsafe requests carrying a body;
//   - bounds the body size and forbids caching of responses.
func apiGuard(cop *http.CrossOriginProtection) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")

		if err := cop.Check(c.Request); err != nil {
			abortWithError(c, http.StatusForbidden, CodeForbidden, "Requête intersite refusée.", nil)
			return
		}
		if !safeMethod(c.Request.Method) && c.Request.ContentLength != 0 {
			mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
			if err != nil || mediaType != "application/json" {
				abortWithError(c, http.StatusUnsupportedMediaType, CodeUnsupportedMedia,
					"Le corps de la requête doit être au format application/json.", nil)
				return
			}
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)
		c.Next()
	}
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// bindJSON decodes the body into dst, rejecting unknown fields and trailing
// data. On failure it writes the error response and returns false.
func bindJSON(c *gin.Context, logger *slog.Logger, dst any) bool {
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		if dec.Decode(&struct{}{}) != io.EOF {
			err = errors.New("trailing data after JSON value")
		}
	}
	if err == nil {
		return true
	}

	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		abortWithError(c, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "Le corps de la requête est trop volumineux.", nil)
		return false
	}
	logger.DebugContext(c.Request.Context(), "invalid json body", "error", err)
	writeError(c, logger, apperror.New(apperror.KindValidation, "Le corps de la requête n'est pas un JSON valide."))
	return false
}
