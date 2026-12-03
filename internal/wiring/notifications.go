package wiring

import (
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/config"
	"deployops/internal/infrastructure/encryption"
	"deployops/internal/infrastructure/notify"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/notifications"
)

// Notifications builds the notification use case (ADR-013). queue may be
// nil in the API, which never publishes events.
func Notifications(cfg config.Config, pool *pgxpool.Pool, queue notifications.Queue, keys *encryption.Keyring, logger *slog.Logger) *notifications.Service {
	n := cfg.Notifications
	sender := notify.New(notify.Options{
		TelegramAPIURL: n.TelegramAPIURL,
		SMTP: notify.SMTPOptions{
			Host: n.SMTP.Host, Port: n.SMTP.Port, Username: n.SMTP.Username, Password: n.SMTP.Password.Reveal(),
			From: n.SMTP.From, TLS: n.SMTP.TLS,
		},
	})
	return notifications.NewService(postgres.NewNotifications(pool), queue, sender, keys, notifications.Options{
		PublicURL: cfg.PublicURL, EmailEnabled: sender.EmailConfigured(), AllowInsecureHTTP: n.AllowInsecureHTTP,
	}, logger.With("component", "notifications"), nil)
}
