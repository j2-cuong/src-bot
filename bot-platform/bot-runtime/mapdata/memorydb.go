package mapdata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type sqliteDeserializer interface {
	Deserialize([]byte) error
}

// openMemoryDB copies one authenticated SQLite image into SQLite-managed RAM.
// No plaintext database file is created on the client machine.
func openMemoryDB(database []byte) (*DB, error) {
	if len(database) < 16 || string(database[:16]) != "SQLite format 3\x00" {
		return nil, errors.New("memory database does not have a SQLite header")
	}
	handle, err := sql.Open("sqlite", "file::memory:")
	if err != nil {
		return nil, err
	}
	handle.SetMaxOpenConns(1)
	handle.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	seed, err := handle.Conn(ctx)
	if err != nil {
		handle.Close()
		return nil, err
	}
	if err := seed.Raw(func(driverConnection any) error {
		deserializer, ok := driverConnection.(sqliteDeserializer)
		if !ok {
			return errors.New("SQLite driver does not support in-memory deserialization")
		}
		return deserializer.Deserialize(database)
	}); err != nil {
		seed.Close()
		handle.Close()
		return nil, fmt.Errorf("deserialize protected map database: %w", err)
	}

	// Pin every query to the deserialized connection so database/sql can never
	// replace it with a fresh, empty in-memory database.
	result := &DB{db: handle, readConn: seed}
	for _, pragma := range []string{"PRAGMA temp_store=MEMORY", "PRAGMA query_only=ON"} {
		if _, err := seed.ExecContext(ctx, pragma); err != nil {
			result.Close()
			return nil, fmt.Errorf("configure protected SQLite runtime: %w", err)
		}
	}
	return result, nil
}
