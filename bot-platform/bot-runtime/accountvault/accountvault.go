// Package accountvault loads the encrypted account catalog embedded in the bot
// and manages durable password changes without storing plaintext on disk.
package accountvault

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/machineprotect"
)

const (
	embeddedDataPurpose         = "kiemthe/bot-platform/account-seed/v3"
	journalStablePurpose        = "kiemthe/bot-platform/account-journal/v2"
	journalLegacyCatalogPurpose = "kiemthe/bot-platform/account-journal/v1"
	legacyCatalog960DigestHex   = "8c9465eccc5fbb53253bdf9b8ddf1538b2a899f13f8a19eef047ba59324dced3"
	legacyCatalog300DigestHex   = "a0b7bde09156255a31bbd90470d3f6c1371447eaab7dc807ff9ded583a877ee8"
	journalVersion              = 1
	maximumSeedJSONSize         = 4 << 20
)

var (
	// ErrAccountNotFound means no embedded account matches the requested name.
	ErrAccountNotFound = errors.New("account was not found in the embedded catalog")
	// ErrPendingNotFound means a password-change operation does not exist.
	ErrPendingNotFound = errors.New("pending password change was not found")
	// ErrPendingExists prevents concurrent password changes for one account.
	ErrPendingExists = errors.New("account already has a pending password change")
	// ErrPasswordUnchanged means the requested password is already effective.
	ErrPasswordUnchanged = errors.New("new password matches the effective password")
	// ErrEmbeddedDataMissing means accountpack has not generated account data.
	ErrEmbeddedDataMissing = errors.New("embedded account data is missing; run tools/accountpack before building")
)

// Account is safe to expose from a management list. It intentionally contains
// no password or password hash.
type Account struct {
	Username           string               `json:"username"`
	Sequence           uint16               `json:"sequence"`
	TeamNumber         uint16               `json:"team_number"`
	TeamPosition       byte                 `json:"team_position"`
	TongName           string               `json:"tong_name"`
	TongKimCamp        accounts.TongKimCamp `json:"tong_kim_camp,omitempty"`
	KinName            string               `json:"kin_name"`
	KinLeaderName      string               `json:"kin_leader_name"`
	KinLeaderOffice    accounts.TongOffice  `json:"kin_leader_office"`
	KinAssistantName   string               `json:"kin_assistant_name,omitempty"`
	RoleName           string               `json:"role_name"`
	Gender             byte                 `json:"gender"`
	Faction            byte                 `json:"faction,omitempty"`
	Route              byte                 `json:"route,omitempty"`
	HomeMapID          int32                `json:"home_map_id,omitempty"`
	HomeMapName        string               `json:"home_map_name,omitempty"`
	PasswordOverridden bool                 `json:"password_overridden"`
}

// Credential is returned only to the internal login flow. Password is omitted
// from JSON to reduce the chance of exposing it through an HTTP response.
type Credential struct {
	Account
	Password string `json:"-"`
}

// PendingChange describes a durable password-change transaction without
// exposing its proposed password.
type PendingChange struct {
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

// PendingCredential is for crash recovery inside trusted Go code. Password is
// excluded from JSON so management endpoints cannot expose it accidentally.
type PendingCredential struct {
	PendingChange
	Password string `json:"-"`
}

type seedRecord struct {
	Username         string               `json:"u"`
	Password         string               `json:"p"`
	Sequence         uint16               `json:"s"`
	TeamNumber       uint16               `json:"n"`
	TeamPosition     byte                 `json:"o"`
	TongName         string               `json:"b"`
	TongKimCamp      accounts.TongKimCamp `json:"c,omitempty"`
	KinName          string               `json:"k"`
	KinLeaderName    string               `json:"l"`
	KinLeaderOffice  accounts.TongOffice  `json:"i,omitempty"`
	KinAssistantName string               `json:"a,omitempty"`
	RoleName         string               `json:"r"`
	Gender           byte                 `json:"g"`
	// Optional numeric values are omitted to keep the protected catalog compact.
	Faction     byte   `json:"f,omitempty"`
	Route       byte   `json:"t,omitempty"`
	HomeMapID   int32  `json:"m,omitempty"`
	HomeMapName string `json:"h,omitempty"`
}

type journalState struct {
	Version   int                        `json:"v"`
	Overrides map[string]passwordRecord  `json:"o,omitempty"`
	Pending   map[string]pendingPassword `json:"p,omitempty"`
}

type passwordRecord struct {
	Password  string    `json:"p"`
	ChangeID  string    `json:"id"`
	UpdatedAt time.Time `json:"at"`
}

type pendingPassword struct {
	Username  string    `json:"u"`
	Password  string    `json:"p"`
	CreatedAt time.Time `json:"at"`
}

type protector interface {
	Protect(plaintext, purpose []byte) ([]byte, error)
	Unprotect(ciphertext, purpose []byte) ([]byte, error)
}

type machineProtector struct{}

func (machineProtector) Protect(plaintext, purpose []byte) ([]byte, error) {
	return machineprotect.Protect(plaintext, purpose)
}

func (machineProtector) Unprotect(ciphertext, purpose []byte) ([]byte, error) {
	return machineprotect.Unprotect(ciphertext, purpose)
}

// Vault owns the embedded catalog and the DPAPI-protected password journal.
// Its methods are safe for concurrent use.
type Vault struct {
	mu              sync.RWMutex
	journalPath     string
	protector       protector
	journalEntropy  []byte
	legacyEntropies [][]byte
	catalogID       string
	records         []seedRecord
	usernameIndexes map[string]int
	roleIndexes     map[string]int
	journal         journalState
}

// Open decrypts the portable generated catalog and loads a machine-bound
// password override journal. journalPath must identify a writable local file.
func Open(journalPath string) (*Vault, error) {
	if len(embeddedAccountData) == 0 || embeddedAccountCount == 0 {
		return nil, ErrEmbeddedDataMissing
	}
	embedded, err := newEmbeddedProtector()
	if err != nil {
		return nil, fmt.Errorf("load account catalog build key: %w", err)
	}
	defer embedded.Clear()
	return openEmbedded(embeddedAccountData, embeddedAccountCount, journalPath, embedded, machineProtector{})
}

// PackEmbedded converts validated account records to compact JSON, compresses
// it, and protects it with the per-build key shared by the release executable.
func PackEmbedded(records []accounts.Account) ([]byte, error) {
	embedded, err := newEmbeddedProtector()
	if err != nil {
		return nil, fmt.Errorf("load account catalog build key: %w", err)
	}
	defer embedded.Clear()
	return packEmbedded(records, embedded)
}

// List returns account metadata in source order and never includes passwords.
func (vault *Vault) List() []Account {
	vault.mu.RLock()
	defer vault.mu.RUnlock()

	result := make([]Account, 0, len(vault.records))
	for _, record := range vault.records {
		_, overridden := vault.journal.Overrides[record.Username]
		result = append(result, Account{
			Username:           record.Username,
			Sequence:           record.Sequence,
			TeamNumber:         record.TeamNumber,
			TeamPosition:       record.TeamPosition,
			TongName:           record.TongName,
			TongKimCamp:        record.TongKimCamp,
			KinName:            record.KinName,
			KinLeaderName:      record.KinLeaderName,
			KinLeaderOffice:    record.KinLeaderOffice,
			KinAssistantName:   record.KinAssistantName,
			RoleName:           record.RoleName,
			Gender:             record.Gender,
			Faction:            record.Faction,
			Route:              record.Route,
			HomeMapID:          record.HomeMapID,
			HomeMapName:        record.HomeMapName,
			PasswordOverridden: overridden,
		})
	}
	return result
}

// Fingerprint returns a deterministic SHA-256 identifier for the complete
// embedded catalog, including credentials, character metadata, and row order.
// It lets the database remember that this exact catalog was provisioned.
func (vault *Vault) Fingerprint() string {
	vault.mu.RLock()
	defer vault.mu.RUnlock()
	return vault.catalogID
}

// Find resolves either an account username or a role name. Username takes
// precedence if a query could match both fields.
func (vault *Vault) Find(query string) (Credential, bool) {
	vault.mu.RLock()
	defer vault.mu.RUnlock()

	key := strings.ToLower(strings.TrimSpace(query))
	index, found := vault.usernameIndexes[key]
	if !found {
		index, found = vault.roleIndexes[key]
	}
	if !found {
		return Credential{}, false
	}
	return vault.credentialLocked(index), true
}

// FindUsername resolves only an account username. Use this for database
// operations so a role with the same text cannot select another credential.
func (vault *Vault) FindUsername(username string) (Credential, bool) {
	vault.mu.RLock()
	defer vault.mu.RUnlock()

	index, found := vault.usernameIndexes[strings.ToLower(strings.TrimSpace(username))]
	if !found {
		return Credential{}, false
	}
	return vault.credentialLocked(index), true
}

// FindRole resolves only a role name. Use this for Lua/API bot selection so an
// account with the same text cannot shadow a valid role.
func (vault *Vault) FindRole(roleName string) (Credential, bool) {
	vault.mu.RLock()
	defer vault.mu.RUnlock()

	index, found := vault.roleIndexes[strings.ToLower(strings.TrimSpace(roleName))]
	if !found {
		return Credential{}, false
	}
	return vault.credentialLocked(index), true
}

// Begin durably records a proposed password before the caller updates the game
// account database. Call Commit after the database write or Rollback on error.
func (vault *Vault) Begin(username, newPassword string) (PendingChange, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()

	username = strings.ToLower(strings.TrimSpace(username))
	index, found := vault.usernameIndexes[username]
	if !found {
		return PendingChange{}, ErrAccountNotFound
	}
	if err := accounts.ValidateCredentials(username, newPassword); err != nil {
		return PendingChange{}, err
	}
	if vault.effectivePasswordLocked(username, index) == newPassword {
		return PendingChange{}, ErrPasswordUnchanged
	}
	for _, change := range vault.journal.Pending {
		if change.Username == username {
			return PendingChange{}, ErrPendingExists
		}
	}

	id, err := newChangeID()
	if err != nil {
		return PendingChange{}, err
	}
	createdAt := time.Now().UTC()
	previous := cloneJournal(vault.journal)
	vault.journal.Pending[id] = pendingPassword{
		Username:  username,
		Password:  newPassword,
		CreatedAt: createdAt,
	}
	if err := vault.saveJournalLocked(); err != nil {
		vault.journal = previous
		return PendingChange{}, err
	}
	return PendingChange{ID: id, Username: username, CreatedAt: createdAt}, nil
}

// Commit makes a pending password effective after the caller successfully
// updates the game account database.
func (vault *Vault) Commit(changeID string) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()

	changeID = strings.TrimSpace(changeID)
	change, found := vault.journal.Pending[changeID]
	if !found {
		return ErrPendingNotFound
	}
	previous := cloneJournal(vault.journal)
	vault.journal.Overrides[change.Username] = passwordRecord{
		Password:  change.Password,
		ChangeID:  changeID,
		UpdatedAt: time.Now().UTC(),
	}
	delete(vault.journal.Pending, changeID)
	if err := vault.saveJournalLocked(); err != nil {
		vault.journal = previous
		return err
	}
	return nil
}

// Rollback removes a pending password after the database update fails.
func (vault *Vault) Rollback(changeID string) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()

	changeID = strings.TrimSpace(changeID)
	if _, found := vault.journal.Pending[changeID]; !found {
		return ErrPendingNotFound
	}
	previous := cloneJournal(vault.journal)
	delete(vault.journal.Pending, changeID)
	if err := vault.saveJournalLocked(); err != nil {
		vault.journal = previous
		return err
	}
	return nil
}

// Pending returns durable incomplete changes in creation order. Passwords are
// intentionally excluded; callers can reconcile them by operation ID.
func (vault *Vault) Pending() []PendingChange {
	vault.mu.RLock()
	defer vault.mu.RUnlock()

	result := make([]PendingChange, 0, len(vault.journal.Pending))
	for id, change := range vault.journal.Pending {
		result = append(result, PendingChange{
			ID:        id,
			Username:  change.Username,
			CreatedAt: change.CreatedAt,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].ID < result[j].ID
		}
		return result[i].CreatedAt.Before(result[j].CreatedAt)
	})
	return result
}

// FindPending returns the proposed credential needed to reconcile a crash
// between updating the game database and committing the local journal.
func (vault *Vault) FindPending(changeID string) (PendingCredential, bool) {
	vault.mu.RLock()
	defer vault.mu.RUnlock()

	changeID = strings.TrimSpace(changeID)
	change, found := vault.journal.Pending[changeID]
	if !found {
		return PendingCredential{}, false
	}
	return PendingCredential{
		PendingChange: PendingChange{
			ID:        changeID,
			Username:  change.Username,
			CreatedAt: change.CreatedAt,
		},
		Password: change.Password,
	}, true
}

func openEmbedded(blob []byte, expectedCount int, journalPath string, dataProtector, journalProtector protector) (*Vault, error) {
	if strings.TrimSpace(journalPath) == "" {
		return nil, errors.New("password journal path is required")
	}
	absolutePath, err := filepath.Abs(journalPath)
	if err != nil {
		return nil, fmt.Errorf("resolve password journal path: %w", err)
	}
	records, err := unpackEmbedded(blob, expectedCount, dataProtector)
	if err != nil {
		return nil, err
	}

	vault := &Vault{
		journalPath:     absolutePath,
		protector:       journalProtector,
		journalEntropy:  []byte(journalStablePurpose),
		legacyEntropies: legacyJournalEntropies(records),
		catalogID:       catalogFingerprint(records),
		records:         records,
		usernameIndexes: make(map[string]int, len(records)),
		roleIndexes:     make(map[string]int, len(records)),
		journal: journalState{
			Version:   journalVersion,
			Overrides: make(map[string]passwordRecord),
			Pending:   make(map[string]pendingPassword),
		},
	}
	for index, record := range records {
		vault.usernameIndexes[strings.ToLower(record.Username)] = index
		vault.roleIndexes[strings.ToLower(record.RoleName)] = index
	}
	if err := vault.loadJournal(); err != nil {
		return nil, err
	}
	return vault, nil
}

func catalogFingerprint(records []seedRecord) string {
	hash := sha256.New()
	var length [4]byte
	var number [2]byte
	writeField := func(value string) {
		binary.LittleEndian.PutUint32(length[:], uint32(len(value)))
		_, _ = hash.Write(length[:])
		_, _ = io.WriteString(hash, value)
	}
	writeUint16 := func(value uint16) {
		binary.LittleEndian.PutUint16(number[:], value)
		_, _ = hash.Write(number[:])
	}
	writeInt32 := func(value int32) {
		binary.LittleEndian.PutUint32(length[:], uint32(value))
		_, _ = hash.Write(length[:])
	}
	for _, record := range records {
		writeField(record.Username)
		writeField(record.Password)
		writeUint16(record.Sequence)
		writeUint16(record.TeamNumber)
		_, _ = hash.Write([]byte{record.TeamPosition})
		writeField(record.TongName)
		_, _ = hash.Write([]byte{byte(record.TongKimCamp)})
		writeField(record.KinName)
		writeField(record.KinLeaderName)
		_, _ = hash.Write([]byte{byte(record.KinLeaderOffice)})
		writeField(record.KinAssistantName)
		writeField(record.RoleName)
		_, _ = hash.Write([]byte{record.Gender, record.Faction, record.Route})
		writeInt32(record.HomeMapID)
		writeField(record.HomeMapName)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func packEmbedded(records []accounts.Account, dataProtector protector) ([]byte, error) {
	if len(records) == 0 {
		return nil, errors.New("account catalog is empty")
	}
	if err := accounts.ValidateCatalog(records); err != nil {
		return nil, err
	}
	compact := make([]seedRecord, 0, len(records))
	seenAccounts := make(map[string]struct{}, len(records))
	seenRoles := make(map[string]struct{}, len(records))
	for _, record := range records {
		if err := accounts.Validate(record); err != nil {
			return nil, err
		}
		usernameKey := strings.ToLower(record.Username)
		if _, exists := seenAccounts[usernameKey]; exists {
			return nil, fmt.Errorf("duplicate account %q", record.Username)
		}
		roleKey := strings.ToLower(record.RoleName)
		if _, exists := seenRoles[roleKey]; exists {
			return nil, fmt.Errorf("duplicate role %q", record.RoleName)
		}
		seenAccounts[usernameKey] = struct{}{}
		seenRoles[roleKey] = struct{}{}
		compact = append(compact, seedRecord{
			Username:         strings.ToLower(record.Username),
			Password:         record.Password,
			Sequence:         record.Sequence,
			TeamNumber:       record.TeamNumber,
			TeamPosition:     record.TeamPosition,
			TongName:         record.TongName,
			TongKimCamp:      record.TongKimCamp,
			KinName:          record.KinName,
			KinLeaderName:    record.KinLeaderName,
			KinLeaderOffice:  record.KinLeaderOffice,
			KinAssistantName: record.KinAssistantName,
			RoleName:         record.RoleName,
			Gender:           record.Gender,
			Faction:          record.Faction,
			Route:            record.Route,
			HomeMapID:        record.HomeMapID,
			HomeMapName:      record.HomeMapName,
		})
	}

	jsonData, err := json.Marshal(compact)
	if err != nil {
		return nil, fmt.Errorf("encode embedded account JSON: %w", err)
	}
	defer clear(jsonData)

	var compressed bytes.Buffer
	compressor, err := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := compressor.Write(jsonData); err != nil {
		_ = compressor.Close()
		return nil, fmt.Errorf("compress embedded account JSON: %w", err)
	}
	if err := compressor.Close(); err != nil {
		return nil, fmt.Errorf("finish embedded account compression: %w", err)
	}
	protected, err := dataProtector.Protect(compressed.Bytes(), []byte(embeddedDataPurpose))
	if err != nil {
		return nil, fmt.Errorf("protect embedded account data: %w", err)
	}
	return protected, nil
}

func unpackEmbedded(blob []byte, expectedCount int, dataProtector protector) ([]seedRecord, error) {
	compressed, err := dataProtector.Unprotect(blob, []byte(embeddedDataPurpose))
	if err != nil {
		return nil, fmt.Errorf("unprotect embedded account data: %w", err)
	}
	defer clear(compressed)

	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("open embedded account compression: %w", err)
	}
	jsonData, readErr := io.ReadAll(io.LimitReader(reader, maximumSeedJSONSize+1))
	closeErr := reader.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read embedded account JSON: %w", readErr)
	}
	defer clear(jsonData)
	if closeErr != nil {
		return nil, fmt.Errorf("close embedded account compression: %w", closeErr)
	}
	if len(jsonData) > maximumSeedJSONSize {
		return nil, errors.New("embedded account JSON exceeds the size limit")
	}

	var records []seedRecord
	decoder := json.NewDecoder(bytes.NewReader(jsonData))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&records); err != nil {
		return nil, fmt.Errorf("decode embedded account JSON: %w", err)
	}
	if err := ensureJSONEnd(decoder); err != nil {
		return nil, err
	}
	if len(records) == 0 || expectedCount > 0 && len(records) != expectedCount {
		return nil, fmt.Errorf("embedded account count mismatch: got %d, want %d", len(records), expectedCount)
	}
	if err := validateSeedRecords(records); err != nil {
		return nil, err
	}
	return records, nil
}

func validateSeedRecords(records []seedRecord) error {
	catalog := make([]accounts.Account, 0, len(records))
	seenAccounts := make(map[string]struct{}, len(records))
	seenRoles := make(map[string]struct{}, len(records))
	for _, record := range records {
		account := accounts.Account{
			Username: record.Username,
			Password: record.Password,
			CharacterData: accounts.CharacterData{
				Sequence:         record.Sequence,
				TeamNumber:       record.TeamNumber,
				TeamPosition:     record.TeamPosition,
				TongName:         record.TongName,
				TongKimCamp:      record.TongKimCamp,
				KinName:          record.KinName,
				KinLeaderName:    record.KinLeaderName,
				KinLeaderOffice:  record.KinLeaderOffice,
				KinAssistantName: record.KinAssistantName,
				RoleName:         record.RoleName,
				Gender:           record.Gender,
				Faction:          record.Faction,
				Route:            record.Route,
				HomeMapID:        record.HomeMapID,
				HomeMapName:      record.HomeMapName,
			},
		}
		if err := accounts.Validate(account); err != nil {
			return fmt.Errorf("validate embedded account: %w", err)
		}
		usernameKey := strings.ToLower(record.Username)
		if _, exists := seenAccounts[usernameKey]; exists {
			return fmt.Errorf("duplicate embedded account %q", record.Username)
		}
		roleKey := strings.ToLower(record.RoleName)
		if _, exists := seenRoles[roleKey]; exists {
			return fmt.Errorf("duplicate embedded role %q", record.RoleName)
		}
		seenAccounts[usernameKey] = struct{}{}
		seenRoles[roleKey] = struct{}{}
		catalog = append(catalog, account)
	}
	if err := accounts.ValidateCatalog(catalog); err != nil {
		return fmt.Errorf("validate embedded catalog: %w", err)
	}
	return nil
}

func (vault *Vault) credentialLocked(index int) Credential {
	record := vault.records[index]
	return Credential{
		Account: Account{
			Username:           record.Username,
			Sequence:           record.Sequence,
			TeamNumber:         record.TeamNumber,
			TeamPosition:       record.TeamPosition,
			TongName:           record.TongName,
			TongKimCamp:        record.TongKimCamp,
			KinName:            record.KinName,
			KinLeaderName:      record.KinLeaderName,
			KinLeaderOffice:    record.KinLeaderOffice,
			KinAssistantName:   record.KinAssistantName,
			RoleName:           record.RoleName,
			Gender:             record.Gender,
			Faction:            record.Faction,
			Route:              record.Route,
			HomeMapID:          record.HomeMapID,
			HomeMapName:        record.HomeMapName,
			PasswordOverridden: vault.hasOverrideLocked(record.Username),
		},
		Password: vault.effectivePasswordLocked(record.Username, index),
	}
}

func (vault *Vault) effectivePasswordLocked(username string, index int) string {
	if override, found := vault.journal.Overrides[username]; found {
		return override.Password
	}
	return vault.records[index].Password
}

func (vault *Vault) hasOverrideLocked(username string) bool {
	_, found := vault.journal.Overrides[username]
	return found
}

func (vault *Vault) loadJournal() error {
	stored, err := vault.readJournalAt(vault.journalPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	vault.journal = stored
	return nil
}

func (vault *Vault) readJournalAt(path string) (journalState, error) {
	protected, err := os.ReadFile(path)
	if err != nil {
		return journalState{}, fmt.Errorf("read password journal: %w", err)
	}
	plaintext, legacy, err := vault.unprotectJournal(protected)
	if err != nil {
		return journalState{}, fmt.Errorf("unprotect password journal: %w", err)
	}
	defer clear(plaintext)

	stored, err := vault.decodeJournal(plaintext)
	if err != nil {
		return journalState{}, err
	}
	if legacy {
		if err := vault.writeJournalAt(path, stored); err != nil {
			return journalState{}, fmt.Errorf("migrate password journal protection: %w", err)
		}
	}
	return stored, nil
}

func (vault *Vault) unprotectJournal(protected []byte) ([]byte, bool, error) {
	plaintext, err := vault.protector.Unprotect(protected, vault.journalEntropy)
	if err == nil {
		return plaintext, false, nil
	}
	currentErr := err
	for _, entropy := range vault.legacyEntropies {
		plaintext, err = vault.protector.Unprotect(protected, entropy)
		if err == nil {
			return plaintext, true, nil
		}
	}
	return nil, false, fmt.Errorf("current and %d legacy purposes failed: %w",
		len(vault.legacyEntropies), currentErr)
}

func (vault *Vault) decodeJournal(plaintext []byte) (journalState, error) {
	var stored journalState
	decoder := json.NewDecoder(bytes.NewReader(plaintext))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&stored); err != nil {
		return journalState{}, fmt.Errorf("decode password journal: %w", err)
	}
	if err := ensureJSONEnd(decoder); err != nil {
		return journalState{}, err
	}
	if stored.Version != journalVersion {
		return journalState{}, fmt.Errorf("unsupported password journal version %d", stored.Version)
	}
	if stored.Overrides == nil {
		stored.Overrides = make(map[string]passwordRecord)
	}
	if stored.Pending == nil {
		stored.Pending = make(map[string]pendingPassword)
	}
	if err := vault.validateJournal(stored); err != nil {
		return journalState{}, err
	}
	return stored, nil
}

// PrepareJournalFleet migrates machine-protected password state before shard
// workers start. Conflicting records fail closed; passwords are never selected
// by timestamp or file order. Superseded shard layouts are archived only after
// every current target has been durably replaced.
func (vault *Vault) PrepareJournalFleet(basePath string, shardCount int,
	owner func(string) (int, bool)) error {
	if vault == nil || shardCount < 1 || owner == nil {
		return errors.New("invalid password journal fleet migration")
	}
	targets := make([]string, shardCount)
	targetSet := make(map[string]struct{}, shardCount)
	for index := range targets {
		targets[index] = journalPathForShard(basePath, index, shardCount)
		targetSet[filepath.Clean(targets[index])] = struct{}{}
	}
	ready, err := vault.journalFleetReady(targets, owner)
	if err != nil {
		return err
	}
	sources, err := exactJournalFleetPaths(basePath)
	if err != nil {
		return err
	}
	if ready {
		return archiveSupersededJournals(sources, targetSet)
	}

	merged := journalState{
		Version: journalVersion, Overrides: make(map[string]passwordRecord),
		Pending: make(map[string]pendingPassword),
	}
	pendingByUsername := make(map[string]string)
	for _, path := range sources {
		stored, readErr := vault.readJournalAt(path)
		if readErr != nil {
			return fmt.Errorf("read password journal migration source %q: %w", path, readErr)
		}
		for username, candidate := range stored.Overrides {
			if existing, found := merged.Overrides[username]; found && !samePasswordRecord(existing, candidate) {
				return fmt.Errorf("conflicting password overrides for account %q", username)
			}
			merged.Overrides[username] = candidate
		}
		for id, candidate := range stored.Pending {
			if existing, found := merged.Pending[id]; found && !samePendingPassword(existing, candidate) {
				return fmt.Errorf("conflicting pending password change %q", id)
			}
			if previousID, found := pendingByUsername[candidate.Username]; found && previousID != id {
				return fmt.Errorf("conflicting pending password changes for account %q", candidate.Username)
			}
			pendingByUsername[candidate.Username] = id
			merged.Pending[id] = candidate
		}
	}

	partitions := make([]journalState, shardCount)
	for index := range partitions {
		partitions[index] = journalState{
			Version: journalVersion, Overrides: make(map[string]passwordRecord),
			Pending: make(map[string]pendingPassword),
		}
	}
	for username, record := range merged.Overrides {
		index, found := owner(username)
		if !found || index < 0 || index >= shardCount {
			continue
		}
		partitions[index].Overrides[username] = record
	}
	for id, record := range merged.Pending {
		index, found := owner(record.Username)
		if !found || index < 0 || index >= shardCount {
			continue
		}
		partitions[index].Pending[id] = record
	}
	for index, target := range targets {
		if err := vault.writeJournalAt(target, partitions[index]); err != nil {
			return fmt.Errorf("write password journal shard %d/%d: %w", index, shardCount, err)
		}
	}
	return archiveSupersededJournals(sources, targetSet)
}

func (vault *Vault) journalFleetReady(targets []string, owner func(string) (int, bool)) (bool, error) {
	for index, path := range targets {
		stored, err := vault.readJournalAt(path)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("validate password journal shard %d/%d: %w", index, len(targets), err)
		}
		for username := range stored.Overrides {
			actual, found := owner(username)
			if !found || actual != index {
				return false, nil
			}
		}
		for _, pending := range stored.Pending {
			actual, found := owner(pending.Username)
			if !found || actual != index {
				return false, nil
			}
		}
	}
	return true, nil
}

func exactJournalFleetPaths(basePath string) ([]string, error) {
	directory := filepath.Dir(basePath)
	baseName := filepath.Base(basePath)
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, 8)
	for _, entry := range entries {
		if entry.IsDir() || !exactJournalFleetName(entry.Name(), baseName) {
			continue
		}
		paths = append(paths, filepath.Join(directory, entry.Name()))
	}
	sort.Strings(paths)
	return paths, nil
}

func exactJournalFleetName(name, baseName string) bool {
	if name == baseName {
		return true
	}
	suffix := strings.TrimPrefix(name, baseName+".shard-")
	if suffix == name {
		return false
	}
	left, right, found := strings.Cut(suffix, "-of-")
	if !found || len(left) != 2 || len(right) != 2 {
		return false
	}
	for _, value := range left + right {
		if value < '0' || value > '9' {
			return false
		}
	}
	return true
}

func journalPathForShard(basePath string, index, count int) string {
	if count <= 1 {
		return basePath
	}
	return fmt.Sprintf("%s.shard-%02d-of-%02d", basePath, index, count)
}

func archiveSupersededJournals(paths []string, targets map[string]struct{}) error {
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	for _, path := range paths {
		if _, current := targets[filepath.Clean(path)]; current {
			continue
		}
		archive := path + ".migrated-" + stamp
		if err := os.Rename(path, archive); err != nil {
			return fmt.Errorf("archive superseded password journal %q: %w", path, err)
		}
	}
	return nil
}

func samePasswordRecord(left, right passwordRecord) bool {
	return left.Password == right.Password && left.ChangeID == right.ChangeID && left.UpdatedAt.Equal(right.UpdatedAt)
}

func samePendingPassword(left, right pendingPassword) bool {
	return left.Username == right.Username && left.Password == right.Password && left.CreatedAt.Equal(right.CreatedAt)
}

func (vault *Vault) validateJournal(stored journalState) error {
	pendingUsers := make(map[string]string, len(stored.Pending))
	for username, override := range stored.Overrides {
		index, found := vault.usernameIndexes[strings.ToLower(username)]
		if !found || vault.records[index].Username != username {
			return fmt.Errorf("password journal references unknown account %q", username)
		}
		if err := accounts.ValidateCredentials(username, override.Password); err != nil {
			return fmt.Errorf("invalid password override for %q: %w", username, err)
		}
		if strings.TrimSpace(override.ChangeID) == "" || override.UpdatedAt.IsZero() {
			return fmt.Errorf("invalid password override metadata for %q", username)
		}
	}
	for id, pending := range stored.Pending {
		if strings.TrimSpace(id) == "" || pending.CreatedAt.IsZero() {
			return errors.New("invalid pending password metadata")
		}
		index, found := vault.usernameIndexes[strings.ToLower(pending.Username)]
		if !found || vault.records[index].Username != pending.Username {
			return fmt.Errorf("pending password references unknown account %q", pending.Username)
		}
		if err := accounts.ValidateCredentials(pending.Username, pending.Password); err != nil {
			return fmt.Errorf("invalid pending password for %q: %w", pending.Username, err)
		}
		if previousID, exists := pendingUsers[pending.Username]; exists {
			return fmt.Errorf("account %q has pending changes %q and %q", pending.Username, previousID, id)
		}
		pendingUsers[pending.Username] = id
	}
	return nil
}

func (vault *Vault) saveJournalLocked() error {
	return vault.writeJournalAt(vault.journalPath, vault.journal)
}

func (vault *Vault) writeJournalAt(path string, journal journalState) error {
	plaintext, err := json.Marshal(journal)
	if err != nil {
		return fmt.Errorf("encode password journal: %w", err)
	}
	defer clear(plaintext)
	protected, err := vault.protector.Protect(plaintext, vault.journalEntropy)
	if err != nil {
		return fmt.Errorf("protect password journal: %w", err)
	}

	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create password journal directory: %w", err)
	}
	temporary, err := os.CreateTemp(directory, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create password journal temp file: %w", err)
	}
	temporaryPath := temporary.Name()
	keepTemporary := true
	defer func() {
		_ = temporary.Close()
		if keepTemporary {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return fmt.Errorf("restrict password journal permissions: %w", err)
	}
	if _, err := temporary.Write(protected); err != nil {
		return fmt.Errorf("write password journal: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync password journal: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close password journal: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace password journal: %w", err)
	}
	keepTemporary = false
	return nil
}

func legacyJournalEntropies(records []seedRecord) [][]byte {
	candidates := [][]byte{
		legacyCatalogJournalPurpose(records),
		legacyCatalogJournalPurposeFromHex(legacyCatalog960DigestHex),
		legacyCatalogJournalPurposeFromHex(legacyCatalog300DigestHex),
	}
	unique := make([][]byte, 0, len(candidates))
	for _, candidate := range candidates {
		duplicate := false
		for _, existing := range unique {
			if bytes.Equal(candidate, existing) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			unique = append(unique, candidate)
		}
	}
	return unique
}

func legacyCatalogJournalPurpose(records []seedRecord) []byte {
	hash := sha256.New()
	for _, record := range records {
		_, _ = io.WriteString(hash, record.Username)
		_, _ = hash.Write([]byte{0})
		_, _ = io.WriteString(hash, record.RoleName)
		_, _ = hash.Write([]byte{0, record.Gender})
	}
	return legacyCatalogJournalPurposeFromDigest(hash.Sum(nil))
}

func legacyCatalogJournalPurposeFromHex(encoded string) []byte {
	digest, err := hex.DecodeString(encoded)
	if err != nil || len(digest) != sha256.Size {
		panic("invalid legacy password journal catalog digest")
	}
	return legacyCatalogJournalPurposeFromDigest(digest)
}

func legacyCatalogJournalPurposeFromDigest(digest []byte) []byte {
	result := append([]byte(journalLegacyCatalogPurpose), 0)
	return append(result, digest...)
}

func newChangeID() (string, error) {
	var random [16]byte
	if _, err := io.ReadFull(rand.Reader, random[:]); err != nil {
		return "", fmt.Errorf("generate password change ID: %w", err)
	}
	return hex.EncodeToString(random[:]), nil
}

func cloneJournal(source journalState) journalState {
	result := journalState{
		Version:   source.Version,
		Overrides: make(map[string]passwordRecord, len(source.Overrides)),
		Pending:   make(map[string]pendingPassword, len(source.Pending)),
	}
	for key, value := range source.Overrides {
		result.Overrides[key] = value
	}
	for key, value := range source.Pending {
		result.Pending[key] = value
	}
	return result
}

func ensureJSONEnd(decoder *json.Decoder) error {
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("JSON contains trailing data")
		}
		return fmt.Errorf("decode trailing JSON data: %w", err)
	}
	return nil
}
