package mapdata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var ErrMapDatabaseSidecar = errors.New("map database has an active SQLite sidecar")

func readValidatedMapDatabase(path string) ([]byte, error) {
	for _, sidecar := range sqliteSidecars(path) {
		if _, err := os.Stat(sidecar); err == nil {
			return nil, fmt.Errorf("%w: %s", ErrMapDatabaseSidecar, filepath.Base(sidecar))
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect SQLite sidecar %s: %w", sidecar, err)
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("map database source is not a regular file")
	}
	if before.Size() <= 0 || before.Size() > protectedMapMaxBytes {
		return nil, fmt.Errorf("map database size %d is outside the supported range", before.Size())
	}
	database, err := io.ReadAll(io.LimitReader(file, protectedMapMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(database) > protectedMapMaxBytes {
		clear(database)
		return nil, fmt.Errorf("map database exceeds %d bytes", protectedMapMaxBytes)
	}
	after, err := file.Stat()
	if err != nil {
		clear(database)
		return nil, err
	}
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) || int64(len(database)) != before.Size() {
		clear(database)
		return nil, errors.New("map database changed while it was being packed")
	}
	for _, sidecar := range sqliteSidecars(path) {
		if _, err := os.Stat(sidecar); err == nil {
			clear(database)
			return nil, fmt.Errorf("%w: %s", ErrMapDatabaseSidecar, filepath.Base(sidecar))
		} else if !errors.Is(err, os.ErrNotExist) {
			clear(database)
			return nil, fmt.Errorf("inspect SQLite sidecar %s: %w", sidecar, err)
		}
	}
	if len(database) < 16 || string(database[:16]) != "SQLite format 3\x00" {
		clear(database)
		return nil, errors.New("map database does not have a SQLite header")
	}
	if err := validateSQLiteSnapshot(database); err != nil {
		clear(database)
		return nil, err
	}
	return database, nil
}

func sqliteSidecars(path string) []string {
	return []string{path + "-wal", path + "-shm", path + "-journal"}
}

func validateSQLiteSnapshot(database []byte) error {
	memory, err := openMemoryDB(database)
	if err != nil {
		return fmt.Errorf("open map database validation snapshot in memory: %w", err)
	}
	defer memory.Close()
	databaseHandle := memory.readConn
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := databaseHandle.ExecContext(ctx, "PRAGMA query_only=ON"); err != nil {
		return fmt.Errorf("enable SQLite query-only validation: %w", err)
	}
	rows, err := databaseHandle.QueryContext(ctx, "PRAGMA quick_check")
	if err != nil {
		return fmt.Errorf("run SQLite quick_check: %w", err)
	}
	quickCheckOK := false
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			rows.Close()
			return fmt.Errorf("read SQLite quick_check: %w", err)
		}
		if strings.EqualFold(strings.TrimSpace(result), "ok") {
			quickCheckOK = true
			continue
		}
		rows.Close()
		return fmt.Errorf("SQLite quick_check failed: %s", result)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !quickCheckOK {
		return errors.New("SQLite quick_check did not return ok")
	}

	requiredQueries := []string{
		"SELECT key, value FROM meta LIMIT 0",
		"SELECT resource, rect_left, rect_top, rect_right, rect_bottom, grid_width, grid_height, bus_count, walkable, region_count, path_sha256, path_blob, obstacle_blob FROM resources LIMIT 0",
		"SELECT map_id, name, resource, info_file, map_type FROM maps LIMIT 0",
		"SELECT info_file, destination, x, y FROM traps LIMIT 0",
	}
	for _, query := range requiredQueries {
		result, err := databaseHandle.QueryContext(ctx, query)
		if err != nil {
			return fmt.Errorf("map database schema mismatch: %w", err)
		}
		if err := result.Close(); err != nil {
			return err
		}
	}
	var maps, resources, dangling int64
	if err := databaseHandle.QueryRowContext(ctx,
		"SELECT (SELECT COUNT(*) FROM maps), (SELECT COUNT(*) FROM resources), "+
			"(SELECT COUNT(*) FROM maps AS m LEFT JOIN resources AS r ON r.resource = m.resource WHERE r.resource IS NULL)").
		Scan(&maps, &resources, &dangling); err != nil {
		return fmt.Errorf("inspect map database catalog: %w", err)
	}
	if maps == 0 || resources == 0 {
		return errors.New("map database contains no maps or resources")
	}
	if dangling != 0 {
		return fmt.Errorf("map database contains %d map rows without a resource", dangling)
	}
	return nil
}
