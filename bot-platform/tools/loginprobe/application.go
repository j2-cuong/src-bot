package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/accountvault"
	"kiemthe/bot-platform/bot-runtime/adminapi"
	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/controlqueue"
	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/registration"
)

const (
	runtimeBishopPort        = 3517
	runtimeCommandMaximumAge = 30 * time.Minute
	runtimeGameProtocol      = 79
	runtimeNativePlace       = 1
)

func runApplication() error {
	port := runtimeBishopPort
	_, runtimeMaxBots, err := effectiveRuntimeBotQuota()
	if err != nil {
		return err
	}
	commandMaxAge := runtimeCommandMaximumAge
	commandMaxAgeSeconds := int(commandMaxAge / time.Second)
	gameVersion := runtimeGameProtocol
	nativePlace := runtimeNativePlace

	// [FIX_DB_AUTOPROVISION 2026-09-06] Kết nối DB tài khoản tự xoay xở: env
	// BOT_DB_* nếu vào được → tự tạo user của bot bằng credential quản trị
	// trong GS1servercfg.ini nếu MySQL từ chối → cuối cùng dùng thẳng tài khoản
	// trong config của server. Không còn cảnh cài server mới xong bot chết vì
	// chưa ai gõ CREATE USER. Xem db_bootstrap.go.
	// databaseConfig là credential ĐANG THỰC SỰ DÙNG (env hay của server) — các
	// tầng dưới (lease triển khai, xác thực admin HTTP, bridge giữa shard) dùng
	// lại đúng cặp user/pass này nên phải lấy từ đây, đừng đọc lại env.
	registrar, databaseConfig, err := openAccountRegistrar()
	if err != nil {
		return err
	}
	defer registrar.Close()

	journalPath, err := credentialStatePath()
	if err != nil {
		return fmt.Errorf("resolve credential journal: %w", err)
	}
	vault, err := openAccountCatalog(journalPath)
	if err != nil {
		return fmt.Errorf("open account catalog: %w", err)
	}
	catalog := vault.List()
	fmt.Printf("ROLE_NAME_CATALOG_OK records=%d policy=cp_utf8_width16\n", len(catalog))
	partition := newShardPartition(catalog, runtimeShardConfig)
	chatRoleOwners := make(map[string]int, len(catalog))
	for _, account := range catalog {
		if owner, found := partition.ownerUsername(account.Username); found {
			chatRoleOwners[account.RoleName] = owner
		}
	}
	botbehavior.ConfigureChatFleet(partition.config.Index, partition.config.Count, chatRoleOwners)
	leaseScope := deploymentLeaseScope(databaseConfig, port)
	shardLease, acquired, err := acquireProcessLease(leaseScope,
		fmt.Sprintf("shard:%s:%d-of-%d", runtimeShardConfig.Affinity,
			runtimeShardConfig.Index, runtimeShardConfig.Count))
	if err != nil {
		return fmt.Errorf("acquire shard process lease: %w", err)
	}
	if !acquired {
		return fmt.Errorf("shard %d/%d is already running for this account catalog",
			runtimeShardConfig.Index, runtimeShardConfig.Count)
	}
	defer shardLease.Close()
	if partition.config.Index == 0 {
		journalBasePath, pathErr := credentialStateBasePath()
		if pathErr != nil {
			return fmt.Errorf("resolve password journal fleet path: %w", pathErr)
		}
		if err := vault.PrepareJournalFleet(journalBasePath, partition.config.Count,
			partition.ownerUsername); err != nil {
			return fmt.Errorf("prepare password journal fleet state: %w", err)
		}
		vault, err = openAccountCatalog(journalPath)
		if err != nil {
			return fmt.Errorf("reload migrated password journal: %w", err)
		}
	} else if partition.config.Count > 1 {
		if _, statErr := os.Stat(journalPath); statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return errors.New("password journal shard state is not initialized; start shard 0 first")
			}
			return fmt.Errorf("validate password journal shard state: %w", statErr)
		}
	}
	configureShardBudgetPartition(partition)
	if err := validateShardFleetCeilings(partition); err != nil {
		return err
	}
	if err := configureShardProcessRuntime(partition); err != nil {
		return err
	}
	// [FIX_SCHEDULE_FROM_DB 2026-09-06] DB state phải mở TRƯỚC initRuntime:
	// lịch hoạt động nay lấy từ bảng activity_schedule, mà initRuntime chính là
	// chỗ nạp lịch (loadActivitySchedule → runtime.go). Mở sau thì lịch luôn
	// rơi về hạt giống nhúng trong exe, mọi chỉnh sửa trong DB thành vô nghĩa.
	//
	// State lâu dài của bot vào MySQL đọc connection từ GS1servercfg.ini
	// ([WebjxDatabase] — cùng cụm DB với server). Auto-create DB + bảng, nạp
	// RAM cache, khôi phục op PENDING; shard 0 dọn state nhân vật đã bị client
	// xóa. Xem gamestate.go.
	stateStore, err := openGameStateStore(runtimeShardConfig.Index)
	if err != nil {
		// [FIX_GAMESTATE_OPTIONAL 2026-09-06] Mặc định vẫn là LỖI CHẾT: luật core
		// §4 nói state lâu dài phải nằm trong MySQL, chạy không DB thì các bước
		// một-lần có thể bị làm lại. Nhưng phải nói rõ phải sửa gì (xem
		// startup_hint.go) và phải có đường thoát cho vận hành khi DB đang hỏng
		// mà vẫn cần bot chạy — BOT_GS_STATE_OPTIONAL=true.
		if !gameStateOptional() {
			return fmt.Errorf("open game state store: %w", err)
		}
		fmt.Fprintf(os.Stderr, "GAMESTATE_DEGRADED error=%q hint=%q\n", clean(err),
			"BOT_GS_STATE_OPTIONAL=true — chạy KHÔNG có DB state: tiến độ ngày/giờ/vĩnh viễn KHÔNG được lưu")
	}
	defer func() {
		if stateStore == nil {
			return
		}
		// Flush persistence queue TRƯỚC khi đóng connection DB: mọi cập nhật
		// tiến trình đang chờ phải xuống đích khi tắt app bình thường.
		flushCtx, flushCancel := context.WithTimeout(context.Background(), gameStateFlushTimeout)
		completed := stateStore.Flush(flushCtx)
		flushCancel()
		if !completed {
			fmt.Fprintf(os.Stderr, "GAMESTATE_FLUSH_INCOMPLETE hint=một phần queue chưa kịp ghi, sẽ đối soát ở lần chạy sau\n")
		}
		if err := stateStore.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "GAMESTATE_CLOSE_ERROR error=%q\n", err)
		}
	}()
	// initRuntime nạp lịch hoạt động từ chính store vừa mở (gieo hạt nếu bảng
	// còn trống) rồi chốt hồ sơ hành vi. Chạy KHÔNG có DB state thì lịch rơi về
	// hạt giống nhúng trong exe — chấp nhận được vì đó là chế độ suy giảm.
	if err := initRuntime(); err != nil {
		return err
	}
	defer closeRuntime()
	// [FIX_SERVER_TIMER_CHECK 2026-09-06] Giờ hoạt động trong DB chỉ đúng khi
	// script server còn nguyên: mốc gọi trận trong tasklist.ini và TIMER_SIGNUP/
	// TIMER_GAME trong define.lua. Đối chiếu ngay lúc khởi động và nói rõ cái
	// nào lệch — xem server_timers.go.
	verifyServerActivityTimers(stateStore)
	if err := reconcilePasswordChanges(registrar, vault); err != nil {
		return err
	}
	if err := ensureAccountCatalogForShard(registrar, vault, partition.config); err != nil {
		return err
	}

	desiredBasePath, err := desiredActiveStateBasePath()
	if err != nil {
		return fmt.Errorf("resolve desired-active state: %w", err)
	}
	if err := prepareDesiredStateFleet(desiredBasePath, vault.Fingerprint(), partition); err != nil {
		return fmt.Errorf("prepare desired-active fleet state: %w", err)
	}
	desiredPath := desiredBasePath + runtimeShardStateSuffix()
	desired, err := openDesiredStateStore(desiredPath, vault.Fingerprint(), partition)
	if err != nil {
		return err
	}
	// Một lần khởi động loginprobe.exe là một PHIÊN VẬN HÀNH MỚI: số lượng bot
	// phải được gọi lại bằng lệnh GM, không được thừa kế từ lần chạy trước.
	//
	// Vì sao phải xoá ở đây: desired-active là sổ ĐANG MUỐN CHẠY, và nó chỉ có
	// Mark chứ không có Unmark. Tắt tiến trình rồi bật lại thì RestoreDesired ở
	// dưới và runDesiredReconciler mỗi 15 giây cùng đọc lại sổ cũ và tự đăng
	// nhập đúng lô bot của lần trước — đó là "tắt bật lại vẫn nhận lệnh mở 6 PT
	// như ban đầu". BOT_START_MODE đã in ra mode=gm_command_only, nên hành vi
	// tự khôi phục lúc khởi động mâu thuẫn với chính hợp đồng đó.
	//
	// Sổ vẫn giữ nguyên tác dụng TRONG một phiên: mọi tài khoản được lệnh GM
	// mở sẽ được Mark lại ngay lúc start, nên reconciler vẫn dựng lại được một
	// phiên bị rớt giữa chừng.
	if err := desired.Reset(); err != nil {
		return fmt.Errorf("reset desired-active state for a new process run: %w", err)
	}
	adminBasePort, err := configuredInt("BOT_ADMIN_BASE_PORT", 18080, 1024, 65472)
	if err != nil {
		return err
	}
	if runtimeAdminBasePortOverride != 0 {
		adminBasePort = runtimeAdminBasePortOverride
	}
	adminAddress := fmt.Sprintf("127.0.0.1:%d", adminBasePort+partition.config.Index)
	controller := newBotController(vault, registrar, partition, desired, adminRoutingConfig{
		BasePort: adminBasePort,
		Username: databaseConfig.User,
		Password: databaseConfig.Password,
	}, leaseScope, port, int32(gameVersion), uint16(nativePlace))
	defer controller.Close()
	handler, err := adminapi.New(adminapi.Config{
		Username: databaseConfig.User,
		Password: databaseConfig.Password,
	}, controller)
	if err != nil {
		return fmt.Errorf("configure admin API: %w", err)
	}
	listener, err := net.Listen("tcp", adminAddress)
	if err != nil {
		return fmt.Errorf("listen admin API on %s: %w", adminAddress, err)
	}

	queueDirectory, err := resolveLuaCommandDirectory()
	if err != nil {
		_ = listener.Close()
		return err
	}
	allRecords := botCharacterRecords(vault)
	configureMapSpreadSlots(allRecords)
	records := partition.filterRecords(allRecords)
	var bridgeClient *shardBridgeClient
	if partition.config.Index == 0 {
		initItemGrant(queueDirectory, botRoleNames(vault))
		initAdminOperations(queueDirectory, allRecords)
		grantBridge, grantOK := runtimeGranter.(*grantqueue.Queue)
		adminBridge, adminOK := runtimeAdminQueue.(*adminqueue.Queue)
		if !grantOK || !adminOK {
			_ = listener.Close()
			return errors.New("shard 0 could not initialize the single-writer GameServer bridge")
		}
		handler = newShardBridgeBroker(grantBridge, adminBridge,
			databaseConfig.User, databaseConfig.Password).Wrap(handler)
		fmt.Printf("SHARD_BRIDGE_OK mode=broker address=http://%s%s\n", adminAddress, shardBridgePath)
	} else {
		bridgeClient = newShardBridgeClient(adminBasePort, databaseConfig.User, databaseConfig.Password)
		runtimeGranter = bridgeClient
		runtimeCashGranter = bridgeClient
		initRemoteAdminOperations(queueDirectory, allRecords, bridgeClient)
		fmt.Printf("SHARD_BRIDGE_OK mode=proxy owner_shard=0 address=http://127.0.0.1:%d%s\n",
			adminBasePort, shardBridgePath)
	}
	creationEnabled := initOrganization(records)
	creatorCount := 0
	if partition.config.Index == 0 {
		var creatorErr error
		creatorCount, creatorErr = publishKinCreatorRoster(queueDirectory, allRecords, creationEnabled)
		if creatorErr != nil {
			_ = listener.Close()
			return fmt.Errorf("publish Kin creator roster in %q: %w", queueDirectory, creatorErr)
		}
		fmt.Printf("KIN_CREATOR_ROSTER_OK path=%q creators=%d source=embedded_catalog\n",
			queueDirectory, creatorCount)

		tongCreatorCount, tongCreatorErr := publishTongCreatorRoster(
			queueDirectory, allRecords, creationEnabled)
		if tongCreatorErr != nil {
			_ = listener.Close()
			return fmt.Errorf("publish Tong creator roster in %q: %w", queueDirectory, tongCreatorErr)
		}
		fmt.Printf("TONG_CREATOR_ROSTER_OK path=%q creators=%d source=embedded_catalog\n",
			queueDirectory, tongCreatorCount)
	}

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
		Processor:   luaCommandProcessor{controller: controller, maximumAge: commandMaxAge},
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
	// Supervisor sở hữu toàn bộ vòng đời cờ dừng và chỉ xóa cờ stale trước khi
	// start fleet. Worker tuyệt đối không xóa cờ: shard khởi động muộn có thể xóa
	// nhầm đúng yêu cầu dừng mà các shard khác chưa kịp quan sát.
	go watchShutdownSentinel(ctx, stop)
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
	go runDesiredReconciler(ctx, controller)
	// Poller 30 giây: hỏi DB (cache RAM) sắp tới hoạt động gì để các lane nhường.
	// Chạy chế độ suy giảm (không DB state) thì không có gì để hỏi.
	if stateStore != nil {
		go runGameStateCalendarPoller(ctx, stateStore)
	}
	stopPartyActivityPoller := startPartyActivityPoller(ctx, stateStore)
	defer stopPartyActivityPoller()
	if bridgeClient != nil {
		go bridgeClient.Run(ctx)
	}
	go runDefenseReconciler(ctx, controller, runtimeAdminQueue)
	restored := controller.RestoreDesired()

	fmt.Printf("ACCOUNT_CATALOG_OK records=%d shard_records=%d encrypted_journal=%q desired_state=%q\n",
		len(vault.List()), partition.ownedCount, journalPath, desiredPath)
	fmt.Printf("BOT_SHARD_OK index=%d count=%d affinity=%s domains=%d accounts=%d distribution=%s restored=%d\n",
		partition.config.Index, partition.config.Count, partition.config.Affinity,
		partition.domains, partition.ownedCount, partition.distribution(), restored)
	fmt.Printf("BOT_START_MODE mode=gm_command_only catalog=%d runtime_max_bots=%d command_max_age_seconds=%d batch_range=1..%d team_range=1..%d batch_options=all\n",
		len(vault.List()), runtimeMaxBots, commandMaxAgeSeconds,
		controlqueue.MaxLoginBatch, controlqueue.MaxLoginTeams)
	fmt.Printf("ADMIN_API_OK address=http://%s auth=db_credentials\n", adminAddress)
	fmt.Printf("BOT_COMMAND_QUEUE_OK directory=%q checkpoint=%q\n", queueDirectory, checkpointStore.Path())

	select {
	case <-ctx.Done():
	case runErr := <-errCh:
		stop()
		drainLiveSessions(context.Background())
		return runErr
	}

	// Rút phiên TRƯỚC khi đóng admin API. Đóng vài trăm socket GS cùng một lúc
	// là một đợt gói dồn nằm gọn trong đúng một khung hình của GameServer; xem
	// session_drain.go để biết số đo và nhịp rút.
	drainLiveSessions(context.Background())

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown admin API: %w", err)
	}
	return nil
}

func deploymentLeaseScope(config registration.Config, bishopPort int) string {
	return fmt.Sprintf("db=%s:%d/%s;bishop=127.0.0.1:%d",
		strings.ToLower(strings.TrimSpace(config.Host)), config.Port,
		strings.ToLower(strings.TrimSpace(config.Database)), bishopPort)
}

func ensureAccountCatalogForShard(registrar *registration.Registrar, vault *accountvault.Vault,
	config shardConfig) error {
	if config.Count == 1 || config.Index == 0 {
		return ensureAccountCatalog(registrar, vault)
	}
	deadline := time.Now().Add(10 * time.Minute)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		ready, err := registrar.CatalogFingerprintMatches(ctx, vault.Fingerprint())
		cancel()
		if err == nil && ready {
			fmt.Printf("REGISTER_CATALOG_SKIP fingerprint=%s reason=provisioned_by_shard_0\n",
				vault.Fingerprint())
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("wait for shard 0 account provisioning: %w", err)
			}
			return errors.New("wait for shard 0 account provisioning timed out")
		}
		time.Sleep(2 * time.Second)
	}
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
				TongKimCamp:      account.TongKimCamp,
				KinName:          account.KinName,
				KinLeaderName:    account.KinLeaderName,
				KinLeaderOffice:  account.KinLeaderOffice,
				KinAssistantName: account.KinAssistantName,
				RoleName:         account.RoleName,
				Gender:           account.Gender,
				Faction:          account.Faction,
				Route:            account.Route,
				HomeMapID:        account.HomeMapID,
				HomeMapName:      account.HomeMapName,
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
