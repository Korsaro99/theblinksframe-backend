package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"

	"golang.org/x/term"

	"theblinksframe-backend/internal/auth"
	"theblinksframe-backend/internal/config"
	"theblinksframe-backend/internal/platform/db"
)

const resetCommandHelp = `usage: api reset-password <phone or email>

Sets a new password for a staff account and logs out all of its devices. It asks for the
new password twice, without showing it. Run it on the server, inside the api container:

  sudo docker compose exec api api reset-password 0241234567`

// resetPassword is the "forgot my password" path while the shop has no SMS or email
// sending: whoever can log in to the server can reset any staff password. That is no new
// power (they could already change the database), and it keeps the account and its
// history, unlike deleting the owner and bootstrapping a new one.
//
// The password is read from the terminal, never from arguments or environment variables,
// so it doesn't end up in the shell history, in `ps` output or in `docker inspect`.
func resetPassword(args []string) error {
	// "024 123 4567" typed without quotes arrives as three arguments: join them.
	login := strings.Join(args, " ")
	if login == "" || strings.HasPrefix(login, "-") {
		return errors.New(resetCommandHelp)
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("reset-password needs a terminal to read the password from; " +
			"use `docker compose exec` (which gives one), not a pipe")
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config:\n%w", err)
	}
	// Messages go to the terminal; the logger only reports problems.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx := context.Background()
	gdb, err := db.Open(ctx, cfg.DatabaseURL, db.Options{MaxOpenConns: 1, MaxIdleConns: 1}, log)
	if err != nil {
		return err
	}
	if sqlDB, err := gdb.DB(); err == nil {
		defer sqlDB.Close()
	}
	svc := auth.NewService(gdb, cfg.JWTSecret, nil, log)

	staff, err := svc.FindStaff(ctx, login)
	if errors.Is(err, auth.ErrNoSuchStaff) {
		return fmt.Errorf("no staff account has the login %q", login)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Setting a new password for %s (%s).\n", staff.Name, staff.Role)
	if !staff.IsActive {
		fmt.Fprintln(os.Stderr, "Note: this account is disabled, so it still can't log in afterwards.")
	}

	// The prompts turn the terminal's echo off. Turn it back on if Ctrl-C stops us
	// mid-prompt, or the shell would stay "blind" afterwards.
	if state, err := term.GetState(int(os.Stdin.Fd())); err == nil {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		go func() {
			<-stop
			_ = term.Restore(int(os.Stdin.Fd()), state)
			fmt.Fprintln(os.Stderr, "\ncancelled: nothing changed")
			os.Exit(1)
		}()
	}
	for {
		pw, err := askPassword("New password (12 to 72 characters, not shown): ")
		if err != nil {
			return err
		}
		if err := auth.CheckNewPassword(pw); err != nil {
			var pe *auth.PasswordError
			if errors.As(err, &pe) {
				fmt.Fprintln(os.Stderr, pe.Message)
				continue
			}
			return err
		}
		again, err := askPassword("Same password again: ")
		if err != nil {
			return err
		}
		if again != pw {
			fmt.Fprintln(os.Stderr, "The two passwords differ. Try again.")
			continue
		}
		if err := svc.ResetPassword(ctx, staff.ID, pw); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Password changed, and every device of this account is logged out.")
		fmt.Fprintln(os.Stderr, "If the login page said \"too many attempts\", wait 15 minutes or restart the api.")
		return nil
	}
}

// askPassword reads one line from the terminal without echoing it. Ctrl-C or Ctrl-D stops.
func askPassword(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if errors.Is(err, io.EOF) {
		return "", errors.New("cancelled: nothing changed")
	}
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	return string(b), nil
}
