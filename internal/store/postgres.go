// Package store contains the PostgreSQL infrastructure.
package store

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"strconv"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"lunarvow/internal/app"
	"lunarvow/internal/config"
	"lunarvow/internal/fault"
	"lunarvow/migrations"
)

func poolConfig(c config.Database, password string) (*pgxpool.Config, error) {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.User, password),
		Host:     net.JoinHostPort(c.Host, strconv.Itoa(c.Port)),
		Path:     "/" + c.Name,
		RawQuery: url.Values{"sslmode": {c.SSLMode}, "connect_timeout": {"3"}, "search_path": {"public"}}.Encode(),
	}
	pc, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return nil, fault.New(fault.Config, "invalid database connection settings")
	}
	pc.MaxConns = int32(c.MaxConnections)
	pc.MinConns = 0
	pc.MinIdleConns = 0
	return pc, nil
}

func Open(ctx context.Context, c config.Database, password string) (*pgxpool.Pool, error) {
	pc, err := poolConfig(c, password)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, fault.New(fault.Database, "cannot create PostgreSQL connection pool")
	}
	return pool, nil
}

func Readiness(pool *pgxpool.Pool) app.Probe {
	return func(ctx context.Context) app.Check {
		var version int64
		err := pool.QueryRow(ctx, `SELECT COALESCE(max(version_id), 0)
			FROM public.goose_db_version WHERE is_applied`).Scan(&version)
		if err != nil {
			if sqlState(err) == "42P01" {
				return app.Check{State: "schema_pending", Code: "run_migrations"}
			}
			return app.Check{State: "unavailable", Code: "database_unavailable"}
		}
		switch {
		case version < migrations.Version:
			return app.Check{State: "schema_pending", Code: "run_migrations"}
		case version > migrations.Version:
			return app.Check{State: "schema_newer", Code: "upgrade_bot"}
		default:
			return app.Check{State: "ready"}
		}
	}
}

func Migrate(ctx context.Context, c config.Database, password, command string, log *slog.Logger) error {
	pc, err := poolConfig(c, password)
	if err != nil {
		return err
	}
	db := stdlib.OpenDB(*pc.ConnConfig)
	defer db.Close()
	db.SetMaxOpenConns(2)
	if err := db.PingContext(ctx); err != nil {
		log.Warn("migration database connection failed", "sqlstate", sqlState(err))
		return fault.New(fault.Database, "cannot connect to PostgreSQL; check network, settings and password file")
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fault.New(fault.Migration, "cannot configure PostgreSQL migration lock")
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithSessionLocker(locker))
	if err != nil {
		return fault.New(fault.Migration, "cannot initialize embedded migrations")
	}
	switch command {
	case "up":
		rows, err := p.Up(ctx)
		if err != nil {
			log.Warn("migration up failed", "sqlstate", sqlState(err))
			return fault.New(fault.Migration, "cannot apply database migrations")
		}
		log.Info("migrations complete", "applied", len(rows))
	case "status":
		rows, err := p.Status(ctx)
		if err != nil {
			log.Warn("migration status failed", "sqlstate", sqlState(err))
			return fault.New(fault.Migration, "cannot read migration status")
		}
		for _, row := range rows {
			log.Info("migration status", "version", row.Source.Version, "state", row.State)
		}
	}
	return nil
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.SQLState()
	}
	return ""
}
