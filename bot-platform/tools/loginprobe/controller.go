package main

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"runtime/debug"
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
	policy      loginPolicy
	admission   *loginAdmission

	mu     sync.RWMutex
	active map[string]struct{}
}

func newBotController(vault *accountvault.Vault, registrar *registration.Registrar, port int, gameVersion int32, nativePlace uint16) *botController {
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	policy := loginPolicyFromEnvironment()
	return &botController{
		vault:       vault,
		registrar:   registrar,
		port:        port,
		gameVersion: gameVersion,
		nativePlace: nativePlace,
		workerCtx:   workerCtx,
		stopWorkers: stopWorkers,
		policy:      policy,
		admission:   newLoginAdmission(policy.MaxConcurrent, policy.StartInterval),
		active:      make(map[string]struct{}),
	}
}

type loginPolicy struct {
	MaxConcurrent int
	StartInterval time.Duration
	BackoffMin    time.Duration
	BackoffMax    time.Duration
	StableAfter   time.Duration
}

func loginPolicyFromEnvironment() loginPolicy {
	policy := loginPolicy{
		MaxConcurrent: 4,
		StartInterval: 500 * time.Millisecond,
		BackoffMin:    5 * time.Second,
		BackoffMax:    5 * time.Minute,
		StableAfter:   2 * time.Minute,
	}
	if value := envInt("BOT_LOGIN_MAX_CONCURRENT", policy.MaxConcurrent); value >= 1 && value <= 32 {
		policy.MaxConcurrent = value
	}
	if value := envInt("BOT_LOGIN_START_INTERVAL_MS", int(policy.StartInterval/time.Millisecond)); value >= 100 && value <= 10000 {
		policy.StartInterval = time.Duration(value) * time.Millisecond
	}
	if value := envInt("BOT_RECONNECT_MIN_SECONDS", int(policy.BackoffMin/time.Second)); value >= 1 {
		policy.BackoffMin = time.Duration(value) * time.Second
	}
	if value := envInt("BOT_RECONNECT_MAX_SECONDS", int(policy.BackoffMax/time.Second)); value >= 1 {
		policy.BackoffMax = time.Duration(value) * time.Second
	}
	if policy.BackoffMax < policy.BackoffMin {
		policy.BackoffMax = policy.BackoffMin
	}
	if value := envInt("BOT_RECONNECT_STABLE_SECONDS", int(policy.StableAfter/time.Second)); value >= 1 {
		policy.StableAfter = time.Duration(value) * time.Second
	}
	return policy
}

type loginAdmission struct {
	slots    chan struct{}
	interval time.Duration
	mu       sync.Mutex
	next     time.Time
}

func newLoginAdmission(maxConcurrent int, interval time.Duration) *loginAdmission {
	return &loginAdmission{slots: make(chan struct{}, maxConcurrent), interval: interval}
}

func (admission *loginAdmission) Acquire(ctx context.Context) bool {
	select {
	case admission.slots <- struct{}{}:
	case <-ctx.Done():
		return false
	}

	admission.mu.Lock()
	now := time.Now()
	startAt := now
	if admission.next.After(startAt) {
		startAt = admission.next
	}
	admission.next = startAt.Add(admission.interval)
	admission.mu.Unlock()

	if wait := time.Until(startAt); wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			admission.Release()
			return false
		case <-timer.C:
		}
	}
	return true
}

func (admission *loginAdmission) Release() {
	<-admission.slots
}

func (policy loginPolicy) retryDelay(failures int, username string) time.Duration {
	if failures < 1 {
		failures = 1
	}
	delay := policy.BackoffMin
	for step := 1; step < failures && delay < policy.BackoffMax; step++ {
		if delay > policy.BackoffMax/2 {
			delay = policy.BackoffMax
			break
		}
		delay *= 2
	}
	if delay >= policy.BackoffMax {
		return policy.BackoffMax
	}
	hash := fnv.New32a()
	_, _ = fmt.Fprintf(hash, "%s:%d", strings.ToLower(username), failures)
	spread := delay / 4
	if spread > 0 {
		delay += time.Duration(uint64(hash.Sum32()) % uint64(spread+1))
	}
	if delay > policy.BackoffMax {
		return policy.BackoffMax
	}
	return delay
}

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
	resolved, candidates := resolveLoginAccountUsername(username, controller.vault.List())
	if resolved == "" {
		return loginAccountNotFoundError(username, candidates)
	}
	credential, found := controller.vault.FindUsername(resolved)
	if !found {
		return adminapi.ErrNotFound
	}
	return controller.startResolvedCredential(credential, "manual_account")
}

func loginAccountNotFoundError(username string, candidates []string) error {
	detail := fmt.Sprintf("requested=%s", username)
	if len(candidates) > 0 {
		detail += " candidates=" + strings.Join(candidates, ",")
	}
	return fmt.Errorf("%w: %s", adminapi.ErrNotFound, detail)
}

func resolveLoginAccountUsername(target string, catalog []accountvault.Account) (string, []string) {
	target = strings.TrimSpace(target)
	for _, account := range catalog {
		if strings.EqualFold(account.Username, target) {
			return account.Username, nil
		}
	}
	return "", singleEditUsernameCandidates(target, catalog)
}

// singleEditUsernameCandidates improves a rejected Admin command without ever
// guessing which account the administrator intended to start.
func singleEditUsernameCandidates(target string, catalog []accountvault.Account) []string {
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		return nil
	}

	var matches []string
	for _, account := range catalog {
		candidate := strings.ToLower(strings.TrimSpace(account.Username))
		if singleUsernameEditApart(target, candidate) {
			matches = append(matches, account.Username)
		}
	}
	return matches
}

func singleUsernameEditApart(left, right string) bool {
	if left == right {
		return false
	}
	if len(left) > len(right) {
		left, right = right, left
	}
	if len(right)-len(left) > 1 {
		return false
	}

	if len(left) == len(right) {
		firstMismatch := -1
		mismatches := 0
		for index := range left {
			if left[index] == right[index] {
				continue
			}
			if firstMismatch < 0 {
				firstMismatch = index
			}
			mismatches++
			if mismatches > 2 {
				return false
			}
		}
		if mismatches == 1 {
			return true
		}
		return mismatches == 2 &&
			firstMismatch+1 < len(left) &&
			left[firstMismatch] == right[firstMismatch+1] &&
			left[firstMismatch+1] == right[firstMismatch]
	}

	leftIndex, rightIndex := 0, 0
	skipped := false
	for leftIndex < len(left) && rightIndex < len(right) {
		if left[leftIndex] == right[rightIndex] {
			leftIndex++
			rightIndex++
			continue
		}
		if skipped {
			return false
		}
		skipped = true
		rightIndex++
	}
	return true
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

// batchSizes là các mốc số lượng cố định được phép cho StartBatch, khớp
// danh sách trắng ở controlqueue.ParseLine. Danh sách trắng thay vì một
// khoảng số: Thẻ Admin không nên gọi lên một số bot tuỳ ý ngoài dự kiến.
var batchSizes = map[int]struct{}{10: {}, 20: {}, 100: {}, 200: {}}

func (controller *botController) StartBatch(ctx context.Context, count int) (batchStartResult, error) {
	if err := ctx.Err(); err != nil {
		return batchStartResult{}, err
	}
	if _, ok := batchSizes[count]; !ok {
		return batchStartResult{}, adminapi.ErrConflict
	}
	return controller.startSelection(ctx, count, fmt.Sprintf("batch_%d", count))
}

// StartAll gọi TOÀN BỘ tài khoản trong catalog lên, không giới hạn ở một mốc
// cố định như StartBatch.
func (controller *botController) StartAll(ctx context.Context) (batchStartResult, error) {
	if err := ctx.Err(); err != nil {
		return batchStartResult{}, err
	}
	return controller.startSelection(ctx, len(controller.vault.List()), "batch_all")
}

func (controller *botController) startSelection(ctx context.Context, count int, mode string) (batchStartResult, error) {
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
		if controller.startCredential(credential, mode, loginStartDelay(index)) {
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
	if !controller.startCredential(credential, mode, 0) {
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
			Sequence:         credential.Sequence,
			TeamNumber:       credential.TeamNumber,
			TeamPosition:     credential.TeamPosition,
			TongName:         credential.TongName,
			KinName:          credential.KinName,
			KinLeaderName:    credential.KinLeaderName,
			KinLeaderOffice:  credential.KinLeaderOffice,
			KinAssistantName: credential.KinAssistantName,
			RoleName:         credential.RoleName,
			Gender:           credential.Gender,
			Faction:          credential.Faction,
			Route:            credential.Route,
		},
	}
}

// loginBatchChunkSize / loginBatchChunkPause chia một đợt gọi hàng loạt thành
// từng lô: mỗi lô loginBatchChunkSize tài khoản quay số Bishop gần như cùng
// lúc, rồi nghỉ loginBatchChunkPause trước khi lô kế tiếp bắt đầu.
//
// Không có giãn cách này, "Gọi Toàn Bộ Bot" (300 tài khoản) bắn hết goroutine
// gần như cùng một khắc: Bishop/Goddess không chịu nổi hàng trăm phiên bắt tay
// cùng lúc và trả về lỗi CHUNG CHUNG hàng loạt — cả đăng nhập lẫn tạo nhân vật
// (result=4 = ROLE_LOGIN_RESULT_UNKNOWN, "thường do dịch vụ dữ liệu nhân vật
// lỗi/quá tải", theo old_src/base/include/protocol/bishopclientprotocol.h:193),
// không liên quan gì tới tài khoản cụ thể nào — thậm chí quá tải tới mức
// GameServer tự thoát và khởi động lại giữa chừng (xem log
// $GS\log\<ngày>\script_*=E.log). Giãn theo LÔ khớp đúng nhịp 10 tài
// khoản/batch đã biết là chạy ổn trước đó, thay vì rải đều từng tài khoản một.
const (
	loginBatchChunkSize  = 10
	loginBatchChunkPause = 1 * time.Second
)

// loginStartDelay tính độ trễ khởi động của tài khoản thứ index (đếm từ 0)
// trong một đợt gọi hàng loạt.
func loginStartDelay(index int) time.Duration {
	return time.Duration(index/loginBatchChunkSize) * loginBatchChunkPause
}

func (controller *botController) startCredential(credential accountvault.Credential, mode string, startDelay time.Duration) bool {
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
		defer func() {
			if recovered := recover(); recovered != nil {
				fmt.Fprintf(os.Stderr,
					"BOT_WORKER_PANIC account=%s role=%s mode=%s panic=%q\n%s",
					record.Username, record.RoleName, mode, recovered, debug.Stack())
			}
		}()
		if startDelay > 0 {
			timer := time.NewTimer(startDelay)
			select {
			case <-controller.workerCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		failureStreak := 0
		for attempt := 1; ; attempt++ {
			if !controller.admission.Acquire(controller.workerCtx) {
				return
			}
			var releaseOnce sync.Once
			releaseAdmission := func() {
				releaseOnce.Do(controller.admission.Release)
			}
			fmt.Printf("ACCOUNT_CONNECT_START account=%s attempt=%d mode=%s\n", record.Username, attempt, mode)
			result := runAccount(record, controller.port, controller.gameVersion, controller.nativePlace, releaseAdmission)
			releaseAdmission()
			select {
			case <-controller.workerCtx.Done():
				return
			default:
			}
			if result.Permanent {
				fmt.Fprintf(os.Stderr,
					"RECONNECT_STOPPED account=%s attempt=%d reason=%s permanent=true\n",
					record.Username, attempt, result.Reason)
				return
			}
			if result.LoggedIn && result.Duration >= controller.policy.StableAfter {
				failureStreak = 0
			}
			failureStreak++
			delay := controller.policy.retryDelay(failureStreak, record.Username)
			fmt.Printf("RECONNECT_SCHEDULED account=%s attempt=%d failures=%d delay_seconds=%.3f reason=%s\n",
				record.Username, attempt, failureStreak, delay.Seconds(), result.Reason)
			timer := time.NewTimer(delay)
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

// DismissTeam fully dismisses one actual server team currently containing bots.
// target has the form "TEAM:<TeamID>", as written to org_teams.tsv.
// Thẻ Admin đọc từ org_teams.tsv rồi gửi lại nguyên văn.
func (controller *botController) DismissTeam(ctx context.Context, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	kind, name, ok := strings.Cut(strings.TrimSpace(target), ":")
	if !ok || strings.TrimSpace(name) == "" {
		return adminapi.ErrConflict
	}
	if runtimeCoordinator == nil {
		return adminapi.ErrConflict
	}
	var coordinatorKind string
	switch strings.ToUpper(strings.TrimSpace(kind)) {
	case "TEAM":
		coordinatorKind = "team"
	case "KIN":
		coordinatorKind = "kin"
	case "TONG":
		coordinatorKind = "tong"
	default:
		return adminapi.ErrConflict
	}
	summary, err := runtimeCoordinator.RequestTeamDismiss(coordinatorKind, name)
	if err != nil {
		fmt.Printf("BOT_TEAM_DISMISS_REJECT target=%s error=%q\n", target, clean(err))
		return adminapi.ErrNotFound
	}
	fmt.Printf("BOT_TEAM_DISMISS_OK target=%s kind=%s name=%s members=%s\n",
		target, summary.Kind, summary.Name, strings.Join(summary.Members, ","))
	return nil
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
		if command.Target == controlqueue.LoginBatchAll {
			_, err = processor.controller.StartAll(ctx)
			break
		}
		count, parseErr := strconv.Atoi(command.Target)
		if parseErr != nil {
			err = adminapi.ErrConflict
			break
		}
		_, err = processor.controller.StartBatch(ctx, count)
	case controlqueue.ActionTeamDismiss:
		err = processor.controller.DismissTeam(ctx, command.Target)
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
