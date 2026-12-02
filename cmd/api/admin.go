package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/term"

	"deployops/internal/config"
	"deployops/internal/domain/apperror"
	"deployops/internal/infrastructure/password"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/auth"
)

// runCreateAdmin creates the initial administrator (ADR-004). The password
// is read from stdin — without echo on a terminal — never from arguments or
// the environment, which other local users may be able to read.
func runCreateAdmin(args []string, stdin *os.File, stderr io.Writer) error {
	fs := flag.NewFlagSet("create-admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	email := fs.String("email", "", "email address of the administrator (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *email == "" || fs.NArg() > 0 {
		fs.Usage()
		return errors.New("create-admin: --email is required and takes no positional argument")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}

	pw, err := readPassword(stdin, stderr)
	if err != nil {
		return err
	}

	pool, err := postgres.NewPool(ctx, postgres.Options{URL: cfg.Database.URL.Reveal(), MaxConns: 2})
	if err != nil {
		return err
	}
	defer pool.Close()

	bootstrap := auth.NewBootstrapper(postgres.NewUsers(pool), password.NewHasher(password.DefaultParams, 1))
	u, err := bootstrap.CreateInitialAdmin(ctx, *email, pw)
	if err != nil {
		return describe(err)
	}
	fmt.Fprintf(stderr, "Administrateur %s créé (id %s).\n", u.Email, u.ID)
	return nil
}

// readPassword prompts twice without echo on a terminal, or reads the first
// line of a pipe (e.g. from a secret file).
func readPassword(stdin *os.File, stderr io.Writer) (string, error) {
	fd := int(stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(io.LimitReader(stdin, 4096)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read password: %w", err)
		}
		pw := strings.TrimRight(line, "\r\n")
		if pw == "" {
			return "", errors.New("aucun mot de passe sur l'entrée standard")
		}
		return pw, nil
	}

	prompt := func(label string) (string, error) {
		fmt.Fprint(stderr, label)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(stderr)
		if err != nil {
			return "", fmt.Errorf("read password: %w", err)
		}
		return string(b), nil
	}
	first, err := prompt("Mot de passe (12 à 128 caractères) : ")
	if err != nil {
		return "", err
	}
	second, err := prompt("Confirmez le mot de passe : ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errors.New("les mots de passe ne correspondent pas")
	}
	return first, nil
}

// describe turns use case errors into a readable message for the operator.
func describe(err error) error {
	appErr, ok := apperror.As(err)
	if !ok {
		return err
	}
	msg := appErr.Message
	for _, d := range appErr.Details {
		msg += "\n  - " + d.Message
	}
	return errors.New(msg)
}
