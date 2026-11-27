// Command seed applies migrations, syncs the permission catalog and creates
// the local development users. Usage: seed [-migrate-only]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"boilerplate/internal/app"
	"boilerplate/internal/modules/auth"
	"boilerplate/internal/modules/permissions"
	"boilerplate/internal/platform/config"
	"boilerplate/internal/platform/logger"
)

func main() {
	migrateOnly := flag.Bool("migrate-only", false, "apply migrations and sync permissions without seeding users")
	adminEmail := flag.String("admin-email", "", "create this user with the admin role (production bootstrap)")
	adminPassword := flag.String("admin-password", "", "password for -admin-email (at least 8 characters)")
	flag.Parse()
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
	logger.New(cfg.LogLevel, "seed")
	cfg.AutoMigrate = true
	cfg.SeedDevUsers = !*migrateOnly && cfg.IsLocal()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a, err := app.New(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
	defer a.Close()
	if *adminEmail != "" {
		if msg := auth.ValidatePassword(*adminPassword); msg != "" || !auth.ValidEmail(*adminEmail) {
			fmt.Fprintln(os.Stderr, "fatal: -admin-email must be a valid email and -admin-password", msg)
			os.Exit(1)
		}
		created, err := a.Auth.EnsureUser(ctx, strings.ToLower(*adminEmail), *adminPassword, "Admin", permissions.RoleAdmin)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fatal:", err)
			os.Exit(1)
		}
		if created {
			fmt.Println("admin created:", *adminEmail)
		} else {
			fmt.Println("user already exists, nothing changed:", *adminEmail)
		}
	}
	if cfg.SeedDevUsers {
		fmt.Printf("done: migrations applied, dev users: %s, %s (passwords in internal/app/app.go)\n", app.DevAdminEmail, app.DevUserEmail)
	} else {
		fmt.Println("done: migrations applied")
	}
}
