// Package registration creates game accounts directly in the account database.
package registration

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

const (
	defaultHost                   = "127.0.0.1"
	defaultPort            uint16 = 3306
	defaultTimeout                = 5 * time.Second
	defaultMaxOpenConns           = 10
	defaultMaxIdleConns           = 5
	defaultConnMaxLifetime        = 5 * time.Minute

	accountCatalogStateKey = "account_catalog_sha256"

	catalogFingerprintQuery  = "SELECT `state_value` FROM `bot_runtime_state` WHERE `state_key` = ? LIMIT 1"
	catalogFingerprintUpsert = "INSERT INTO `bot_runtime_state` (`state_key`, `state_value`) VALUES (?, ?) " +
		"ON DUPLICATE KEY UPDATE `state_value` = VALUES(`state_value`)"
	createRuntimeStateTable = "CREATE TABLE IF NOT EXISTS `bot_runtime_state` (" +
		"`state_key` VARCHAR(64) NOT NULL, " +
		"`state_value` VARCHAR(255) NOT NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`state_key`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8"
)

// Status describes the result of ensuring an account exists.
type Status string

const (
	StatusCreated Status = "created"
	StatusExists  Status = "exists"
)

var (
	// ErrAccountNotFound means the requested login name does not exist.
	ErrAccountNotFound = errors.New("account does not exist")
	// ErrPasswordHashMismatch means the username exists with another password.
	ErrPasswordHashMismatch = errors.New("account exists with a different password hash")
)

// Config contains the account database connection settings. Zero-valued
// connection limits and timeouts use package defaults.
type Config struct {
	Host     string
	Port     uint16
	User     string
	Password string
	Database string

	Timeout         time.Duration
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

// Registrar registers accounts in the account table.
type Registrar struct {
	db *sql.DB
}

// New opens and verifies a reusable account database connection.
func New(config Config) (*Registrar, error) {
	config, err := normalizeConfig(config)
	if err != nil {
		return nil, err
	}

	driverConfig := mysql.Config{
		User:                 config.User,
		Passwd:               config.Password,
		Net:                  "tcp",
		Addr:                 net.JoinHostPort(config.Host, fmt.Sprintf("%d", config.Port)),
		DBName:               config.Database,
		AllowNativePasswords: true,
		Timeout:              config.Timeout,
		ReadTimeout:          config.ReadTimeout,
		WriteTimeout:         config.WriteTimeout,
	}
	db, err := sql.Open("mysql", driverConfig.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("open account database: %w", err)
	}
	db.SetMaxOpenConns(config.MaxOpenConns)
	db.SetMaxIdleConns(config.MaxIdleConns)
	db.SetConnMaxLifetime(config.ConnMaxLifetime)

	ctx, cancel := context.WithTimeout(context.Background(), config.Timeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect account database: %w", err)
	}

	return &Registrar{db: db}, nil
}

// Ensure creates username when it does not exist. If it already exists, the
// stored MD5 password must match the requested password.
func (registrar *Registrar) Ensure(ctx context.Context, username, password string) (Status, error) {
	if registrar == nil || registrar.db == nil {
		return "", errors.New("registration registrar is not initialized")
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return "", errors.New("username is required")
	}
	if password == "" {
		return "", errors.New("password is required")
	}

	expectedHash := passwordMD5(password)
	status, err := registrar.checkExisting(ctx, username, expectedHash)
	if err != nil || status != "" {
		return status, err
	}

	_, err = registrar.db.ExecContext(ctx,
		"INSERT INTO account (loginName, password_hash) VALUES (?, ?)",
		username, expectedHash,
	)
	if err == nil {
		return StatusCreated, nil
	}

	var mysqlError *mysql.MySQLError
	if errors.As(err, &mysqlError) && mysqlError.Number == 1062 {
		status, checkErr := registrar.checkExisting(ctx, username, expectedHash)
		if checkErr != nil || status != "" {
			return status, checkErr
		}
	}
	return "", fmt.Errorf("insert account: %w", err)
}

// MatchesPassword reports whether password matches the lowercase MD5 hash used
// by the HomePage login and password-change flows.
func (registrar *Registrar) MatchesPassword(ctx context.Context, username, password string) (bool, error) {
	if registrar == nil || registrar.db == nil {
		return false, errors.New("registration registrar is not initialized")
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return false, errors.New("username is required")
	}
	if password == "" {
		return false, errors.New("password is required")
	}

	storedHash, err := registrar.storedPasswordHash(ctx, username)
	if errors.Is(err, ErrAccountNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.EqualFold(storedHash, passwordMD5(password)), nil
}

// ChangePassword verifies the current HomePage-compatible MD5 hash and then
// updates it conditionally so a concurrent password change cannot be lost.
func (registrar *Registrar) ChangePassword(ctx context.Context, username, currentPassword, newPassword string) error {
	if registrar == nil || registrar.db == nil {
		return errors.New("registration registrar is not initialized")
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return errors.New("username is required")
	}
	if currentPassword == "" {
		return errors.New("current password is required")
	}
	if newPassword == "" {
		return errors.New("new password is required")
	}

	storedHash, err := registrar.storedPasswordHash(ctx, username)
	if err != nil {
		return err
	}
	if !strings.EqualFold(storedHash, passwordMD5(currentPassword)) {
		return ErrPasswordHashMismatch
	}

	newHash := passwordMD5(newPassword)
	result, err := registrar.db.ExecContext(ctx,
		"UPDATE `account` SET `password_hash` = ? WHERE `loginName` = ? AND `password_hash` = ?",
		newHash, username, storedHash,
	)
	if err != nil {
		return fmt.Errorf("update account password: %w", err)
	}
	affectedRows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read updated account count: %w", err)
	}
	if affectedRows == 1 {
		return nil
	}
	if affectedRows > 1 {
		return fmt.Errorf("update account password affected %d rows", affectedRows)
	}

	// Treat a concurrent update to the requested value as an idempotent success.
	currentHash, err := registrar.storedPasswordHash(ctx, username)
	if err != nil {
		return err
	}
	if strings.EqualFold(currentHash, newHash) {
		return nil
	}
	return ErrPasswordHashMismatch
}

// CatalogFingerprintMatches reports whether the account catalog has already
// been reconciled. A missing runtime-state table is initialized lazily and is
// treated as a cache miss so callers perform the first reconciliation.
func (registrar *Registrar) CatalogFingerprintMatches(ctx context.Context, fingerprint string) (bool, error) {
	if registrar == nil || registrar.db == nil {
		return false, errors.New("registration registrar is not initialized")
	}
	if err := validateCatalogFingerprint(fingerprint); err != nil {
		return false, err
	}

	var storedFingerprint string
	err := registrar.db.QueryRowContext(ctx, catalogFingerprintQuery, accountCatalogStateKey).Scan(&storedFingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if isMissingTableError(err) {
		if err := registrar.createRuntimeStateTable(ctx); err != nil {
			return false, err
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query account catalog fingerprint: %w", err)
	}
	return storedFingerprint == fingerprint, nil
}

// StoreCatalogFingerprint records that the account catalog was reconciled.
// The upsert keeps this operation idempotent across restarts.
func (registrar *Registrar) StoreCatalogFingerprint(ctx context.Context, fingerprint string) error {
	if registrar == nil || registrar.db == nil {
		return errors.New("registration registrar is not initialized")
	}
	if err := validateCatalogFingerprint(fingerprint); err != nil {
		return err
	}

	_, err := registrar.db.ExecContext(ctx, catalogFingerprintUpsert, accountCatalogStateKey, fingerprint)
	if isMissingTableError(err) {
		if err := registrar.createRuntimeStateTable(ctx); err != nil {
			return err
		}
		_, err = registrar.db.ExecContext(ctx, catalogFingerprintUpsert, accountCatalogStateKey, fingerprint)
	}
	if err != nil {
		return fmt.Errorf("store account catalog fingerprint: %w", err)
	}
	return nil
}

// Close releases the database connection pool.
func (registrar *Registrar) Close() error {
	if registrar == nil || registrar.db == nil {
		return nil
	}
	return registrar.db.Close()
}

func (registrar *Registrar) checkExisting(ctx context.Context, username, expectedHash string) (Status, error) {
	storedHash, err := registrar.storedPasswordHash(ctx, username)
	if errors.Is(err, ErrAccountNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(strings.TrimSpace(storedHash), expectedHash) {
		return "", ErrPasswordHashMismatch
	}
	return StatusExists, nil
}

func (registrar *Registrar) storedPasswordHash(ctx context.Context, username string) (string, error) {
	var storedHash string
	err := registrar.db.QueryRowContext(ctx,
		"SELECT `password_hash` FROM `account` WHERE `loginName` = ? LIMIT 1",
		username,
	).Scan(&storedHash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAccountNotFound
	}
	if err != nil {
		return "", fmt.Errorf("query account: %w", err)
	}
	return strings.TrimSpace(storedHash), nil
}

func (registrar *Registrar) createRuntimeStateTable(ctx context.Context) error {
	if _, err := registrar.db.ExecContext(ctx, createRuntimeStateTable); err != nil {
		return fmt.Errorf("create bot runtime state table: %w", err)
	}
	return nil
}

func isMissingTableError(err error) bool {
	var mysqlError *mysql.MySQLError
	return errors.As(err, &mysqlError) && mysqlError.Number == 1146
}

func validateCatalogFingerprint(fingerprint string) error {
	if len(fingerprint) != 64 {
		return errors.New("account catalog fingerprint must be a lowercase SHA-256 hex string")
	}
	for _, character := range fingerprint {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return errors.New("account catalog fingerprint must be a lowercase SHA-256 hex string")
		}
	}
	return nil
}

func normalizeConfig(config Config) (Config, error) {
	config.Host = strings.TrimSpace(config.Host)
	config.User = strings.TrimSpace(config.User)
	config.Database = strings.TrimSpace(config.Database)

	if config.Host == "" {
		config.Host = defaultHost
	}
	if config.Port == 0 {
		config.Port = defaultPort
	}
	if config.User == "" {
		return Config{}, errors.New("database user is required")
	}
	if config.Database == "" {
		return Config{}, errors.New("database name is required")
	}
	if config.Timeout < 0 || config.ReadTimeout < 0 || config.WriteTimeout < 0 ||
		config.MaxOpenConns < 0 || config.MaxIdleConns < 0 || config.ConnMaxLifetime < 0 {
		return Config{}, errors.New("database timeouts and connection limits cannot be negative")
	}
	if config.Timeout == 0 {
		config.Timeout = defaultTimeout
	}
	if config.ReadTimeout == 0 {
		config.ReadTimeout = defaultTimeout
	}
	if config.WriteTimeout == 0 {
		config.WriteTimeout = defaultTimeout
	}
	if config.MaxOpenConns == 0 {
		config.MaxOpenConns = defaultMaxOpenConns
	}
	if config.MaxIdleConns == 0 {
		config.MaxIdleConns = defaultMaxIdleConns
	}
	if config.MaxIdleConns > config.MaxOpenConns {
		return Config{}, errors.New("MaxIdleConns cannot exceed MaxOpenConns")
	}
	if config.ConnMaxLifetime == 0 {
		config.ConnMaxLifetime = defaultConnMaxLifetime
	}
	return config, nil
}

func passwordMD5(password string) string {
	digest := md5.Sum([]byte(password))
	return hex.EncodeToString(digest[:])
}
