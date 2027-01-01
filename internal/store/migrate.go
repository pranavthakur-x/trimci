package store

import (
	"context"
	"embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/obs"
)

//go:embed migrations/*.sql
var schema embed.FS

func migrate(ctx context.Context, pool *pgxpool.Pool) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.migrate")
	defer span.End(&err)
	files, err := schema.ReadDir("migrations")
	if err != nil {
		return err
	}
	// ReadDir returns lexical order. Acquire the same transaction lock before
	// checking each version, including on upgrades from an unversioned 001.
	for _, file := range files {
		version := file.Name()
		sql, err := schema.ReadFile("migrations/" + version)
		if err != nil {
			return err
		}
		for retry := 0; ; retry++ {
			err = applyMigration(ctx, pool, version, string(sql))
			if err == nil {
				break
			}
			var pg *pgconn.PgError
			if retry >= 2 || !errors.As(err, &pg) || pg.Code != "55P03" {
				return apperr.Wrap(apperr.CodeInternal, "store.migrate", "failed applying "+version, err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	return nil
}

func applyMigration(ctx context.Context, pool *pgxpool.Pool, version, sql string) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '4s';
   SELECT pg_advisory_xact_lock(791307120911);
   CREATE TABLE IF NOT EXISTS trimci_schema_versions (
    version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now()
   )`); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM trimci_schema_versions WHERE version=$1)", version).Scan(&exists); err != nil || exists {
			return err
		}
		if _, err := tx.Exec(ctx, sql); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO trimci_schema_versions(version) VALUES ($1)", version)
		return err
	})
}
