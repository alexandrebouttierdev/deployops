package httpapi

import (
	"log/slog"
	"math"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"deployops/internal/domain/apperror"
)

// Error codes exposed in the normalized error body.
const (
	CodeValidation       = "VALIDATION_ERROR"
	CodeNotFound         = "NOT_FOUND"
	CodeConflict         = "CONFLICT"
	CodeUnauthorized     = "UNAUTHORIZED"
	CodeForbidden        = "FORBIDDEN"
	CodeUnavailable      = "SERVICE_UNAVAILABLE"
	CodeMethodNotAllowed = "METHOD_NOT_ALLOWED"
	CodeRateLimited      = "RATE_LIMITED"
	CodeUnsupportedMedia = "UNSUPPORTED_MEDIA_TYPE"
	CodePayloadTooLarge  = "PAYLOAD_TOO_LARGE"
	CodeInternal         = "INTERNAL_ERROR"
)

const internalErrorMessage = "Une erreur interne est survenue."

// errorBody is the normalized error format (specification §8.3).
type errorBody struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code    string        `json:"code"`
	Message string        `json:"message"`
	Details []errorDetail `json:"details"`
}

type errorDetail struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

var kindToHTTP = map[apperror.Kind]struct {
	status int
	code   string
}{
	apperror.KindValidation:   {http.StatusBadRequest, CodeValidation},
	apperror.KindNotFound:     {http.StatusNotFound, CodeNotFound},
	apperror.KindConflict:     {http.StatusConflict, CodeConflict},
	apperror.KindUnauthorized: {http.StatusUnauthorized, CodeUnauthorized},
	apperror.KindForbidden:    {http.StatusForbidden, CodeForbidden},
	apperror.KindUnavailable:  {http.StatusServiceUnavailable, CodeUnavailable},
	apperror.KindRateLimited:  {http.StatusTooManyRequests, CodeRateLimited},
}

// writeError translates err into the normalized error response. Errors that
// are not *apperror.Error become a generic 500 whose cause is only logged.
func writeError(c *gin.Context, logger *slog.Logger, err error) {
	ctx := c.Request.Context()

	appErr, ok := apperror.As(err)
	if !ok {
		logger.ErrorContext(ctx, "internal error", "error", err)
		abortWithError(c, http.StatusInternalServerError, CodeInternal, internalErrorMessage, nil)
		return
	}

	mapping, known := kindToHTTP[appErr.Kind]
	if !known {
		logger.ErrorContext(ctx, "unmapped error kind", "kind", appErr.Kind, "error", err)
		abortWithError(c, http.StatusInternalServerError, CodeInternal, internalErrorMessage, nil)
		return
	}
	if mapping.status >= http.StatusInternalServerError {
		logger.ErrorContext(ctx, "request failed", "error", err)
	} else {
		logger.DebugContext(ctx, "request rejected", "error", err)
	}

	if appErr.Kind == apperror.KindRateLimited && appErr.RetryAfter > 0 {
		c.Header("Retry-After", strconv.Itoa(int(math.Ceil(appErr.RetryAfter.Seconds()))))
	}

	details := make([]errorDetail, 0, len(appErr.Details))
	for _, d := range appErr.Details {
		details = append(details, errorDetail{Field: d.Field, Message: d.Message})
	}
	abortWithError(c, mapping.status, mapping.code, appErr.Message, details)
}

func abortWithError(c *gin.Context, status int, code, message string, details []errorDetail) {
	if details == nil {
		details = []errorDetail{}
	}
	c.AbortWithStatusJSON(status, errorBody{Error: errorPayload{Code: code, Message: message, Details: details}})
}
