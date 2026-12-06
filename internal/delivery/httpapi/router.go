// Package httpapi is the HTTP delivery layer of the DeployOps API. Gin is
// confined to this package: handlers translate requests into use case calls
// with a context.Context and never pass *gin.Context further.
package httpapi

import (
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"deployops/internal/delivery/probe"
	"deployops/internal/metrics"
)

// Dependencies are the collaborators required to build the router.
type Dependencies struct {
	Logger *slog.Logger
	Probe  *probe.Handler
	Auth   AuthService
	Cookie CookieConfig
	// Feature services; the routes of a nil service are not registered.
	GitConnections GitConnectionService
	Applications   ApplicationService
	EnvVars        EnvVarService
	Deployments    DeploymentService
	Webhooks       WebhookService
	Domains        DomainService
	DNSProviders   DNSProviderService
	Security       SecurityService
	Notifications  NotificationService
	Users          UserService
	// Metrics, when set, records request counts and latencies; MetricsToken
	// protects GET /metrics (empty: disabled).
	Metrics      *metrics.Registry
	MetricsToken string
	// Audit records sensitive actions; AuditLog lists them.
	Audit    AuditRecorder
	AuditLog AuditService
	// Challenges serves ACME HTTP-01 answers (public route).
	Challenges ChallengeService
	// WebhookLimiter throttles webhook deliveries per client IP.
	WebhookLimiter Limiter
	// PublicURL is the external URL of DeployOps, used to show webhook URLs.
	PublicURL string
	// Exposure is the exposure mode of the platform (ADR-016, ADR-017):
	// "lan", "direct" or "cloudflare-tunnel"; empty means "direct".
	Exposure string
	// TrustedProxies lists the IPs/CIDRs allowed to set forwarding headers.
	TrustedProxies []string
	// TrustedOrigins lists the browser origins, besides the API's own, that
	// may send state-changing requests.
	TrustedOrigins []string
	// Web is the built web interface (index.html and assets/), served for
	// every path outside the API; nil disables it.
	Web fs.FS
	// Now defaults to time.Now.
	Now func() time.Time
}

// NewRouter assembles the HTTP handler of the API.
func NewRouter(deps Dependencies) (http.Handler, error) {
	gin.SetMode(gin.ReleaseMode)

	r := gin.New()
	r.HandleMethodNotAllowed = true
	if err := r.SetTrustedProxies(deps.TrustedProxies); err != nil {
		return nil, fmt.Errorf("set trusted proxies: %w", err)
	}

	if deps.Auth == nil {
		return nil, fmt.Errorf("router: auth service is required")
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}

	cop := http.NewCrossOriginProtection()
	for _, origin := range deps.TrustedOrigins {
		if err := cop.AddTrustedOrigin(origin); err != nil {
			return nil, fmt.Errorf("trusted origin %q: %w", origin, err)
		}
	}

	r.Use(requestID(), accessLog(deps.Logger), recovery(deps.Logger),
		securityHeaders(strings.HasPrefix(deps.PublicURL, "https://")), cors(deps.TrustedOrigins))

	if deps.Audit != nil {
		r.Use(auditTrail(deps.Audit, deps.Logger, deps.Now))
	}

	if deps.Metrics != nil {
		r.Use(requestMetrics(deps.Metrics))
		r.GET("/metrics", gin.WrapH(metrics.Handler(deps.Metrics, deps.MetricsToken)))
	}

	r.GET("/health", gin.WrapF(deps.Probe.Liveness))
	r.GET("/ready", gin.WrapF(deps.Probe.Readiness))

	authH := &authHandlers{svc: deps.Auth, cookie: deps.Cookie, logger: deps.Logger, now: deps.Now}

	// Provider webhooks: authenticated by signature, outside sessions and
	// the browser CSRF guard.
	var hooks *webhookHandlers
	if deps.Webhooks != nil {
		hooks = &webhookHandlers{svc: deps.Webhooks, limiter: deps.WebhookLimiter, publicURL: deps.PublicURL, logger: deps.Logger}
		r.POST("/api/v1/webhooks/:provider/:id", hooks.receive)
	}

	// ACME HTTP-01 answers, routed here by Traefik for every host (ADR-011).
	if deps.Challenges != nil {
		r.GET("/.well-known/acme-challenge/:token", acmeChallenge(deps.Challenges, deps.Logger))
	}

	v1 := r.Group("/api/v1", apiGuard(cop))
	v1.POST("/auth/login", authH.login)
	v1.POST("/auth/logout", authH.logout)

	var usersH *userHandlers
	if deps.Users != nil {
		usersH = &userHandlers{svc: deps.Users, logger: deps.Logger, now: deps.Now}
		// Password links authenticate the request themselves (ADR-015).
		v1.POST("/auth/password-link/inspect", usersH.inspectLink)
		v1.POST("/auth/password-link", usersH.setPassword)
	}

	// Routes below require an authenticated session.
	authed := v1.Group("", authH.requireSession)
	authed.GET("/auth/me", authH.me)
	authed.GET("/platform", platformInfo(deps.Exposure))

	if usersH != nil {
		authed.PUT("/auth/password", usersH.changePassword)
		authed.GET("/users", usersH.list)
		authed.POST("/users", usersH.invite)
		authed.PATCH("/users/:id", usersH.update)
		authed.DELETE("/users/:id", usersH.remove)
		authed.POST("/users/:id/password-link", usersH.issueLink)
	}

	if deps.GitConnections != nil {
		g := &gitConnectionHandlers{svc: deps.GitConnections, logger: deps.Logger, now: deps.Now}
		authed.GET("/git-connections", g.list)
		authed.POST("/git-connections", g.create)
		authed.GET("/git-connections/:id", g.get)
		authed.PATCH("/git-connections/:id", g.update)
		authed.DELETE("/git-connections/:id", g.remove)
		authed.PUT("/git-connections/:id/token", g.replaceToken)
		authed.POST("/git-connections/:id/verify", g.verify)
		authed.GET("/git-connections/:id/repositories", g.repositories)
		authed.GET("/git-connections/:id/repositories/:repo/branches", g.branches)
	}

	if deps.Applications != nil {
		a := &applicationHandlers{svc: deps.Applications, logger: deps.Logger}
		authed.GET("/applications", a.list)
		authed.POST("/applications", a.create)
		authed.GET("/applications/:id", a.get)
		authed.PATCH("/applications/:id", a.update)
		authed.DELETE("/applications/:id", a.remove)
		authed.PUT("/applications/:id/environments/:environment", a.putEnvironment)
		authed.DELETE("/applications/:id/environments/:environment", a.deleteEnvironment)
	}

	if hooks != nil {
		authed.GET("/applications/:id/webhook", hooks.info)
		authed.POST("/applications/:id/webhook/secret", hooks.rotateSecret)
	}

	if deps.Deployments != nil {
		d := &deploymentHandlers{svc: deps.Deployments, logger: deps.Logger}
		authed.GET("/applications/:id/deployments", d.list)
		authed.POST("/applications/:id/environments/:environment/deployments", d.deploy)
		authed.GET("/deployments", d.recent)
		authed.GET("/deployments/:id", d.get)
		authed.GET("/deployments/:id/logs", d.logs)
		authed.POST("/deployments/:id/cancel", d.cancel)
		authed.POST("/deployments/:id/redeploy", d.redeploy)
	}

	if deps.EnvVars != nil {
		e := &envVarHandlers{svc: deps.EnvVars, logger: deps.Logger}
		authed.GET("/applications/:id/environments/:environment/variables", e.list)
		authed.PUT("/applications/:id/environments/:environment/variables/:key", e.put)
		authed.DELETE("/applications/:id/environments/:environment/variables/:key", e.remove)
	}

	if deps.Domains != nil {
		h := &domainHandlers{svc: deps.Domains, logger: deps.Logger}
		authed.GET("/applications/:id/domains", h.list)
		authed.POST("/applications/:id/environments/:environment/domains", h.create)
		authed.PATCH("/domains/:id", h.update)
		authed.DELETE("/domains/:id", h.remove)
		authed.POST("/domains/:id/primary", h.action(deps.Domains.SetPrimary))
		authed.POST("/domains/:id/dns-check", h.action(deps.Domains.CheckDNS))
		authed.POST("/domains/:id/certificate", h.action(deps.Domains.RequestCertificate))
	}

	if deps.Security != nil {
		h := &securityHandlers{svc: deps.Security, logger: deps.Logger}
		authed.GET("/applications/:id/security-policy", h.getPolicy)
		authed.PUT("/applications/:id/security-policy", h.putPolicy)
		authed.GET("/deployments/:id/security", h.report)
		authed.GET("/deployments/:id/security/findings", h.findings)
		authed.GET("/deployments/:id/sbom", h.sbom)
	}

	if deps.AuditLog != nil {
		h := &auditHandlers{svc: deps.AuditLog, logger: deps.Logger}
		authed.GET("/audit-logs", h.list)
	}

	if deps.DNSProviders != nil {
		h := &dnsProviderHandlers{svc: deps.DNSProviders, logger: deps.Logger}
		authed.GET("/dns-providers", h.list)
		authed.POST("/dns-providers", h.create)
		authed.PATCH("/dns-providers/:id", h.update)
		authed.POST("/dns-providers/:id/verify", h.verify)
		authed.DELETE("/dns-providers/:id", h.remove)
	}

	if deps.Notifications != nil {
		h := &notificationHandlers{svc: deps.Notifications, logger: deps.Logger}
		authed.GET("/notification-channels", h.list)
		authed.POST("/notification-channels", h.create)
		authed.PATCH("/notification-channels/:id", h.update)
		authed.DELETE("/notification-channels/:id", h.remove)
		authed.POST("/notification-channels/:id/test", h.test)
		authed.GET("/notification-channels/:id/deliveries", h.deliveries)
	}

	var web func(*gin.Context) bool
	if deps.Web != nil {
		web = webApp(deps.Web)
	}
	r.NoRoute(func(c *gin.Context) {
		if web != nil && web(c) {
			return
		}
		abortWithError(c, http.StatusNotFound, CodeNotFound, "Ressource introuvable.", nil)
	})
	r.NoMethod(func(c *gin.Context) {
		abortWithError(c, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "Méthode non autorisée.", nil)
	})

	return r, nil
}
