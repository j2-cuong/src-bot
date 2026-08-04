package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/accountvault"
	"kiemthe/bot-platform/bot-runtime/adminapi"
	"kiemthe/bot-platform/bot-runtime/controlqueue"
	"kiemthe/bot-platform/bot-runtime/registration"
)

const adminAPIAddress = "127.0.0.1:18080"

func runApplication() error {
	port, err := configuredInt("BOT_BISHOP_PORT", 3517, 1, 65535)
	if err != nil {
		return err
	}
	handshakeOnly, err := configuredBool("BOT_HANDSHAKE_ONLY", false)
	if err != nil {
		return err
	}
	if handshakeOnly {
		runHandshake(port)
		return nil
	}
	initRuntime()
	defer closeRuntime()

	gameVersion, err := configuredInt("BOT_GAME_PROTOCOL_VERSION", 79, 0, 255)
	if err != nil {
		return err
	}
	nativePlace, err := configuredInt("BOT_NATIVE_PLACE", 1, 1, 8)
	if err != nil {
		return err
	}

	databaseConfig, err := registrationConfigFromEnvironment()
	if err != nil {
		return err
	}
	registrar, err := registration.New(databaseConfig)
	if err != nil {
		return err
	}
	defer registrar.Close()

	journalPath, err := credentialStatePath()
	if err != nil {
		return fmt.Errorf("resolve credential journal: %w", err)
	}
	vault, err := accountvault.Open(journalPath)
	if err != nil {
		return fmt.Errorf("open embedded account catalog: %w", err)
	}
	if err := reconcilePasswordChanges(registrar, vault); err != nil {
		return err
	}
	if err := ensureAccountCatalog(registrar, vault); err != nil {
		return err
	}

	controller := newBotController(vault, registrar, port, int32(gameVersion), uint16(nativePlace))
	defer controller.Close()
	handler, err := adminapi.New(adminapi.Config{
		Username: databaseConfig.User,
		Password: databaseConfig.Password,
	}, controller)
	if err != nil {
		return fmt.Errorf("configure admin API: %w", err)
	}
	listener, err := net.Listen("tcp", adminAPIAddress)
	if err != nil {
		return fmt.Errorf("listen admin API on %s: %w", adminAPIAddress, err)
	}

	queueDirectory, err := resolveLuaCommandDirectory()
	if err != nil {
		_ = listener.Close()
		return err
	}
	records := botCharacterRecords(vault)
	initItemGrant(queueDirectory, botRoleNames(vault))
	initAdminOperations(queueDirectory, records)
	creationEnabled := initOrganization(records)
	creatorCount, creatorErr := publishKinCreatorRoster(queueDirectory, records, creationEnabled)
	if creatorErr != nil {
		_ = listener.Close()
		return fmt.Errorf("publish Kin creator roster in %q: %w", queueDirectory, creatorErr)
	}
	fmt.Printf("KIN_CREATOR_ROSTER_OK path=%q creators=%d source=embedded_catalog\n",
		queueDirectory, creatorCount)

	checkpointPath, err := queueCheckpointPath()
	if err != nil {
		_ = listener.Close()
		return fmt.Errorf("resolve Lua queue checkpoint: %w", err)
	}
	checkpointStore, err := controlqueue.NewFileCheckpointStore(checkpointPath)
	if err != nil {
		_ = listener.Close()
		return fmt.Errorf("open Lua queue checkpoint: %w", err)
	}
	poller, err := controlqueue.NewPoller(controlqueue.Config{
		Directory:   queueDirectory,
		Interval:    500 * time.Millisecond,
		Processor:   luaCommandProcessor{controller: controller},
		Checkpoints: checkpointStore,
		OnReject: func(rejected controlqueue.RejectedLine) {
			fmt.Fprintf(os.Stderr, "BOT_COMMAND_REJECT file=%s offset=%d error=%q\n", rejected.File, rejected.Offset, clean(rejected.Err))
		},
		OnError: func(err error) {
			fmt.Fprintf(os.Stderr, "BOT_COMMAND_ERROR error=%q\n", clean(err))
		},
	})
	if err != nil {
		_ = listener.Close()
		return fmt.Errorf("configure Lua command queue: %w", err)
	}

	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 * 1024,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 2)
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("serve admin API: %w", serveErr)
		}
	}()
	go func() {
		if pollErr := poller.Run(ctx); pollErr != nil && !errors.Is(pollErr, context.Canceled) {
			errCh <- fmt.Errorf("run Lua command queue: %w", pollErr)
		}
	}()
	go runTeamStatusWriter(ctx, queueDirectory)

	fmt.Printf("ACCOUNT_CATALOG_OK records=%d encrypted_journal=%q\n", len(vault.List()), journalPath)
	fmt.Printf("BOT_START_MODE mode=gm_command_only catalog=%d batch_options=10,20\n", len(vault.List()))
	fmt.Printf("ADMIN_API_OK address=http://%s auth=db_credentials\n", adminAPIAddress)
	fmt.Printf("BOT_COMMAND_QUEUE_OK directory=%q checkpoint=%q\n", queueDirectory, checkpointStore.Path())

	select {
	case <-ctx.Done():
	case runErr := <-errCh:
		stop()
		return runErr
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown admin API: %w", err)
	}
	return nil
}

// botRoleNames liệt kê tên nhân vật của mọi bot trong catalog, dùng làm danh bạ
// cho script cấp vật phẩm phía GameServer.
func botRoleNames(vault *accountvault.Vault) []string {
	metadata := vault.List()
	roles := make([]string, 0, len(metadata))
	for _, account := range metadata {
		if account.RoleName != "" {
			roles = append(roles, account.RoleName)
		}
	}
	return roles
}

// botCharacterRecords trả về phần METADATA nhân vật của mọi bot, không kèm mật
// khẩu, để dựng catalog tổ chức.
//
// Dùng Vault.List() chứ không đọc lại data.txt: file nguồn không có mặt trên máy
// chạy bot, và bảng nhúng mới là thứ đã được ký theo máy.
func botCharacterRecords(vault *accountvault.Vault) []accounts.Account {
	metadata := vault.List()
	records := make([]accounts.Account, 0, len(metadata))
	for _, account := range metadata {
		records = append(records, accounts.Account{
			Username: account.Username,
			CharacterData: accounts.CharacterData{
				Sequence:         account.Sequence,
				TeamNumber:       account.TeamNumber,
				TeamPosition:     account.TeamPosition,
				TongName:         account.TongName,
				KinName:          account.KinName,
				KinLeaderName:    account.KinLeaderName,
				KinLeaderOffice:  account.KinLeaderOffice,
				KinAssistantName: account.KinAssistantName,
				RoleName:         account.RoleName,
				Gender:           account.Gender,
				Faction:          account.Faction,
				Route:            account.Route,
			},
		})
	}
	return records
}

func ensureAccountCatalog(registrar *registration.Registrar, vault *accountvault.Vault) error {
	fingerprint := vault.Fingerprint()
	stateCtx, stateCancel := context.WithTimeout(context.Background(), 8*time.Second)
	alreadyProvisioned, err := registrar.CatalogFingerprintMatches(stateCtx, fingerprint)
	stateCancel()
	if err != nil {
		return fmt.Errorf("check account catalog state: %w", err)
	}
	if alreadyProvisioned {
		fmt.Printf("REGISTER_CATALOG_SKIP fingerprint=%s reason=already_provisioned\n", fingerprint)
		return nil
	}

	var succeeded, failed int
	for _, metadata := range vault.List() {
		credential, found := vault.FindUsername(metadata.Username)
		if !found {
			failed++
			logRegistrationError(metadata.Username, "catalog_lookup", accountvault.ErrAccountNotFound)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		status, err := registrar.Ensure(ctx, credential.Username, credential.Password)
		cancel()
		if err != nil {
			failed++
			logRegistrationError(credential.Username, "ensure", err)
			continue
		}
		succeeded++
		fmt.Printf("REGISTER_OK account=%s status=%s\n", credential.Username, status)
	}
	if failed > 0 {
		return fmt.Errorf("account catalog provisioning failed for %d of %d accounts", failed, succeeded+failed)
	}

	storeCtx, storeCancel := context.WithTimeout(context.Background(), 8*time.Second)
	err = registrar.StoreCatalogFingerprint(storeCtx, fingerprint)
	storeCancel()
	if err != nil {
		return fmt.Errorf("store account catalog state: %w", err)
	}
	fmt.Printf("REGISTER_CATALOG_DONE success=%d failed=0 fingerprint=%s\n", succeeded, fingerprint)
	return nil
}

func reconcilePasswordChanges(registrar *registration.Registrar, vault *accountvault.Vault) error {
	for _, pending := range vault.Pending() {
		credential, found := vault.FindPending(pending.ID)
		if !found {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		matches, err := registrar.MatchesPassword(ctx, credential.Username, credential.Password)
		cancel()
		if err != nil {
			return fmt.Errorf("reconcile password change for %s: %w", credential.Username, err)
		}
		if matches {
			if err := vault.Commit(credential.ID); err != nil {
				return fmt.Errorf("commit reconciled password change for %s: %w", credential.Username, err)
			}
			fmt.Printf("PASSWORD_CHANGE_RECOVERED account=%s result=committed\n", credential.Username)
			continue
		}
		if err := vault.Rollback(credential.ID); err != nil {
			return fmt.Errorf("rollback password change for %s: %w", credential.Username, err)
		}
		fmt.Printf("PASSWORD_CHANGE_RECOVERED account=%s result=rolled_back\n", credential.Username)
	}
	return nil
}
