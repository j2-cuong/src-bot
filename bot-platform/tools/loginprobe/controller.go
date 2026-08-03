package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/accountvault"
	"kiemthe/bot-platform/bot-runtime/adminapi"
	"kiemthe/bot-platform/bot-runtime/controlqueue"
	"kiemthe/bot-platform/bot-runtime/registration"
)

const luaCommandMaximumAge = 5 * time.Minute

var luaAdminRoles = map[string]struct{}{
	"Administrator": {},
	"GameMaster":    {},
}

type botController struct {
	vault       *accountvault.Vault
	registrar   *registration.Registrar
	port        int
	gameVersion int32
	nativePlace uint16
	workerCtx   context.Context
	stopWorkers context.CancelFunc

	mu     sync.RWMutex
	active map[string]struct{}
}

func newBotController(vault *accountvault.Vault, registrar *registration.Registrar, port int, gameVersion int32, nativePlace uint16) *botController {
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	return &botController{
		vault:       vault,
		registrar:   registrar,
		port:        port,
		gameVersion: gameVersion,
		nativePlace: nativePlace,
		workerCtx:   workerCtx,
		stopWorkers: stopWorkers,
		active:      make(map[string]struct{}),
	}
}

const reconnectDelay = 5 * time.Second

func (controller *botController) Close() {
	if controller != nil && controller.stopWorkers != nil {
		controller.stopWorkers()
	}
}

func (controller *botController) ListAccounts(ctx context.Context) ([]adminapi.Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	metadata := controller.vault.List()
	result := make([]adminapi.Account, 0, len(metadata))
	controller.mu.RLock()
	defer controller.mu.RUnlock()
	for _, account := range metadata {
		state := "idle"
		if _, found := controller.active[strings.ToLower(account.Username)]; found {
			state = "active"
		}
		result = append(result, adminapi.Account{
			Username: account.Username,
			Role:     account.RoleName,
			Gender:   accounts.GenderName(account.Gender),
			State:    state,
		})
	}
	return result, nil
}

func (controller *botController) LoginRole(ctx context.Context, role string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	role = strings.TrimSpace(role)
	credential, found := controller.vault.FindRole(role)
	if !found || !strings.EqualFold(credential.RoleName, role) {
		return adminapi.ErrNotFound
	}
	return controller.startResolvedCredential(credential, "manual_role")
}

func (controller *botController) LoginAccount(ctx context.Context, username string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	username = strings.TrimSpace(username)
	credential, found := controller.vault.FindUsername(username)
	if !found || !strings.EqualFold(credential.Username, username) {
		return adminapi.ErrNotFound
	}
	return controller.startResolvedCredential(credential, "manual_account")
}

func (controller *botController) LoginTarget(ctx context.Context, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target = strings.TrimSpace(target)
	credential, found := controller.vault.Find(target)
	if !found {
		return adminapi.ErrNotFound
	}
	return controller.startResolvedCredential(credential, "manual_target")
}

type batchStartResult struct {
	Requested     int
	Selected      int
	Started       int
	AlreadyActive int
	Missing       int
}

func (controller *botController) StartBatch(ctx context.Context, count int) (batchStartResult, error) {
	if err := ctx.Err(); err != nil {
		return batchStartResult{}, err
	}
	if count != 10 && count != 20 {
		return batchStartResult{}, adminapi.ErrConflict
	}

	metadata := controller.vault.List()
	selected := count
	if selected > len(metadata) {
		selected = len(metadata)
	}
	result := batchStartResult{Requested: count, Selected: selected}
	for index := 0; index < selected; index++ {
		account := metadata[index]
		credential, found := controller.vault.FindUsername(account.Username)
		if !found {
			result.Missing++
			logLoginError(account.Username, account.RoleName, "catalog_lookup", accountvault.ErrAccountNotFound)
			continue
		}
		if controller.startCredential(credential, fmt.Sprintf("batch_%d", count)) {
			result.Started++
		} else {
			result.AlreadyActive++
		}
	}
	fmt.Printf("BOT_BATCH_START requested=%d selected=%d started=%d already_active=%d missing=%d\n",
		result.Requested, result.Selected, result.Started, result.AlreadyActive, result.Missing)
	return result, nil
}

func (controller *botController) startResolvedCredential(credential accountvault.Credential, mode string) error {
	if !controller.startCredential(credential, mode) {
		return adminapi.ErrConflict
	}
	fmt.Printf("BOT_LOGIN_ACCEPTED account=%s role=%s mode=%s\n", credential.Username, credential.RoleName, mode)
	return nil
}

func accountFromCredential(credential accountvault.Credential) accounts.Account {
	return accounts.Account{
		Username: credential.Username,
		Password: credential.Password,
		CharacterData: accounts.CharacterData{
			Sequence:        credential.Sequence,
			TeamNumber:      credential.TeamNumber,
			TeamPosition:    credential.TeamPosition,
			TongName:        credential.TongName,
			KinName:         credential.KinName,
			KinLeaderName:   credential.KinLeaderName,
			KinLeaderOffice: credential.KinLeaderOffice,
			RoleName:        credential.RoleName,
			Gender:          credential.Gender,
			Faction:         credential.Faction,
			Route:           credential.Route,
		},
	}
}

func (controller *botController) startCredential(credential accountvault.Credential, mode string) bool {
	usernameKey := strings.ToLower(credential.Username)

	controller.mu.Lock()
	if _, active := controller.active[usernameKey]; active {
		controller.mu.Unlock()
		return false
	}
	controller.active[usernameKey] = struct{}{}
	controller.mu.Unlock()

	record := accountFromCredential(credential)
	go func() {
		defer func() {
			controller.mu.Lock()
			delete(controller.active, usernameKey)
			controller.mu.Unlock()
		}()
		for attempt := 1; ; attempt++ {
			fmt.Printf("ACCOUNT_CONNECT_START account=%s attempt=%d mode=%s\n", record.Username, attempt, mode)
			runAccount(record, controller.port, controller.gameVersion, controller.nativePlace)
			select {
			case <-controller.workerCtx.Done():
				return
			default:
			}
			fmt.Printf("RECONNECT_SCHEDULED account=%s attempt=%d delay_seconds=%d\n", record.Username, attempt, int(reconnectDelay/time.Second))
			timer := time.NewTimer(reconnectDelay)
			select {
			case <-controller.workerCtx.Done():
				if !timer.Stop() {
					<-timer.C
				}
				return
			case <-timer.C:
			}
		}
	}()
	return true
}

func (controller *botController) ChangeAccountPassword(ctx context.Context, username, newPassword string) (resultErr error) {
	username = strings.ToLower(strings.TrimSpace(username))
	credential, found := controller.vault.FindUsername(username)
	if !found || !strings.EqualFold(credential.Username, username) {
		return adminapi.ErrNotFound
	}

	change, err := controller.vault.Begin(credential.Username, newPassword)
	if err != nil {
		if errors.Is(err, accountvault.ErrAccountNotFound) {
			return adminapi.ErrNotFound
		}
		if errors.Is(err, accountvault.ErrPendingExists) || errors.Is(err, accountvault.ErrPasswordUnchanged) {
			return adminapi.ErrConflict
		}
		return fmt.Errorf("stage password change: %w", err)
	}
	defer func() {
		if resultErr != nil {
			fmt.Fprintf(os.Stderr, "PASSWORD_CHANGE_ERROR account=%s error=%q\n", credential.Username, clean(resultErr))
		}
	}()

	if err := controller.registrar.ChangePassword(ctx, credential.Username, credential.Password, newPassword); err != nil {
		verifyCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		newPasswordEffective, verifyErr := controller.registrar.MatchesPassword(verifyCtx, credential.Username, newPassword)
		cancel()
		if verifyErr == nil && newPasswordEffective {
			if commitErr := controller.vault.Commit(change.ID); commitErr != nil {
				return fmt.Errorf("database changed after ambiguous error %v; commit password journal: %w", err, commitErr)
			}
			fmt.Printf("PASSWORD_CHANGE_OK account=%s status=reconciled\n", credential.Username)
			return nil
		}
		if errors.Is(err, registration.ErrAccountNotFound) || errors.Is(err, registration.ErrPasswordHashMismatch) {
			if rollbackErr := controller.vault.Rollback(change.ID); rollbackErr != nil {
				return fmt.Errorf("change database password: %w; rollback journal: %v", err, rollbackErr)
			}
		}
		switch {
		case errors.Is(err, registration.ErrAccountNotFound):
			return adminapi.ErrNotFound
		case errors.Is(err, registration.ErrPasswordHashMismatch):
			return adminapi.ErrConflict
		case verifyErr != nil:
			return fmt.Errorf("change database password: %w; verification failed and pending journal was retained: %v", err, verifyErr)
		default:
			return fmt.Errorf("change database password: %w; pending journal was retained for startup reconciliation", err)
		}
	}
	if err := controller.vault.Commit(change.ID); err != nil {
		return fmt.Errorf("commit password journal: %w", err)
	}
	fmt.Printf("PASSWORD_CHANGE_OK account=%s\n", credential.Username)
	return nil
}

type luaCommandProcessor struct {
	controller *botController
}

func (processor luaCommandProcessor) Process(ctx context.Context, command controlqueue.Command) error {
	if err := validateLuaCommand(command, time.Now()); err != nil {
		fmt.Fprintf(os.Stderr, "BOT_COMMAND_REJECT request=%s action=%s target=%s admin_account=%s admin_role=%s server_id=%d error=%q\n",
			command.RequestID, command.Action, command.Target, command.AdminAccount, command.AdminRole, command.ServerID, clean(err))
		return nil
	}
	var err error
	switch command.Action {
	case controlqueue.ActionLoginAccount:
		err = processor.controller.LoginAccount(ctx, command.Target)
	case controlqueue.ActionLoginRole:
		err = processor.controller.LoginRole(ctx, command.Target)
	case controlqueue.ActionLogin:
		err = processor.controller.LoginTarget(ctx, command.Target)
	case controlqueue.ActionLoginBatch:
		count, parseErr := strconv.Atoi(command.Target)
		if parseErr != nil {
			err = adminapi.ErrConflict
			break
		}
		_, err = processor.controller.StartBatch(ctx, count)
	default:
		err = adminapi.ErrConflict
	}
	if err == nil {
		fmt.Printf("BOT_COMMAND_OK request=%s action=%s target=%s admin_account=%s admin_role=%s server_id=%d\n",
			command.RequestID, command.Action, command.Target, command.AdminAccount, command.AdminRole, command.ServerID)
		return nil
	}
	if errors.Is(err, adminapi.ErrNotFound) || errors.Is(err, adminapi.ErrConflict) {
		fmt.Fprintf(os.Stderr, "BOT_COMMAND_REJECT request=%s action=%s target=%s admin_account=%s admin_role=%s server_id=%d error=%q\n",
			command.RequestID, command.Action, command.Target, command.AdminAccount, command.AdminRole, command.ServerID, clean(err))
		return nil
	}
	return err
}

func validateLuaCommand(command controlqueue.Command, now time.Time) error {
	if _, allowed := luaAdminRoles[command.AdminRole]; !allowed {
		return errors.New("admin role is not allowed")
	}
	issuedAt := time.Unix(command.IssuedAtUnix, 0)
	if issuedAt.Before(now.Add(-luaCommandMaximumAge)) || issuedAt.After(now.Add(luaCommandMaximumAge)) {
		return errors.New("command timestamp is outside the allowed window")
	}
	return nil
}
