package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/accountvault"
	"kiemthe/bot-platform/bot-runtime/adminapi"
	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/controlqueue"
	"kiemthe/bot-platform/bot-runtime/licenseguard"
	"kiemthe/bot-platform/bot-runtime/registration"
)

const (
	luaCommandFutureSkew          = 5 * time.Minute
	luaImmediateCommandMaximumAge = 5 * time.Minute
	botStartAdmissionIdentity     = "bot-start-admission"
)

var errBotStartAdmissionBusy = errors.New("bot start admission is busy")

var luaAdminRoles = map[string]struct{}{
	"Administrator": {},
	"GameMaster":    {},
}

type botController struct {
	vault       *accountvault.Vault
	registrar   *registration.Registrar
	partition   *shardPartition
	desired     *desiredStateStore
	adminRoute  adminRoutingConfig
	leaseScope  string
	port        int
	gameVersion int32
	nativePlace uint16
	workerCtx   context.Context
	stopWorkers context.CancelFunc
	policy      loginPolicy
	admission   *loginAdmission
	handoff     *loginAdmission

	mu      sync.RWMutex
	active  map[string]*botWorkerLease
	blocked map[string]credentialBlock
	panics  map[string]int
}

type adminRoutingConfig struct {
	BasePort int
	Username string
	Password string
}

type credentialBlock struct {
	Permanent bool
	Until     time.Time
}

// Unknown create failures are bounded per worker run. A manual start clears
// the quarantine, but automatic reconciliation must not loop forever.
const (
	roleCreateWarnAfter       = 3
	roleCreateQuarantineAfter = 5
	roleCreateQuarantine      = 30 * time.Minute

	// roleSelectStalePrefix, roleSelectStaleRetryCap và roleSelectStaleWarnAfter
	// xử lý một lớp lỗi riêng: chọn nhân vật bị từ chối vì PHIÊN CŨ CHƯA ĐƯỢC
	// DỌN.
	//
	// Nó xảy ra khi một GameServer chết đột ngột: Gamecenter vẫn coi nhân vật là
	// đang trong game nên mọi lần chọn lại đều trả ACTION_FAILED. Đo trên log
	// 24/08/2026: GS2 (cổng 6042) chết lúc 20:36, đúng 24 tài khoản dính, mỗi
	// tài khoản 8 lượt ROLE_SELECT result=2, và không tài khoản nào vào lại được
	// cho tới hết log.
	//
	// Hai điều bản cũ làm sai. Một, nó đẩy lớp lỗi này vào cùng đường lùi mũ với
	// lỗi mạng, nên tới lượt thứ tám khoảng cách đã là 226 giây — trong khi trạng
	// thái phía server thường tự hết sau vài chục giây, tức bot ngủ qua đúng lúc
	// nó có thể vào được. Hai, nó không kêu gì cả: nhìn RECONNECT_SCHEDULED chỉ
	// thấy reason=connection_ended nên người vận hành không biết có 24 nhân vật
	// đang nằm ngoài cuộc.
	//
	// Trần 30 giây đủ thưa để không thành vòng lặp nóng (mỗi lần thử là một phiên
	// Bishop đầy đủ, và loginAdmission vẫn giới hạn số phiên đồng thời) nhưng đủ
	// dày để bắt được cửa sổ mở ra ngay sau khi Gamecenter dọn xong.
	roleSelectStalePrefix    = "role_select_result_"
	roleSelectStaleRetryCap  = 30 * time.Second
	roleSelectStaleWarnAfter = 4
)

type botWorkerLease struct {
	account *processLease
	quota   *botQuotaLease
}

func (lease *botWorkerLease) Close() error {
	if lease == nil {
		return nil
	}
	var first error
	if lease.quota != nil {
		first = lease.quota.Close()
	}
	if lease.account != nil {
		if err := lease.account.Close(); first == nil {
			first = err
		}
	}
	return first
}

func newBotController(vault *accountvault.Vault, registrar *registration.Registrar,
	partition *shardPartition, desired *desiredStateStore, adminRoute adminRoutingConfig,
	leaseScope string, port int, gameVersion int32, nativePlace uint16) *botController {
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	policy := loginPolicyFromCode()
	return &botController{
		vault:       vault,
		registrar:   registrar,
		partition:   partition,
		desired:     desired,
		adminRoute:  adminRoute,
		leaseScope:  leaseScope,
		port:        port,
		gameVersion: gameVersion,
		nativePlace: nativePlace,
		workerCtx:   workerCtx,
		stopWorkers: stopWorkers,
		policy:      policy,
		admission: newLoginAdmission(policy.MaxConcurrent, policy.StartInterval,
			policy.InitialDelay),
		handoff: newLoginAdmission(runtimeGSHandoffConcurrent, runtimeGSHandoffInterval,
			(runtimeGSHandoffInterval/time.Duration(runtimeShardBudgetCount))*
				time.Duration(runtimeShardBudgetIndex)),
		active:  make(map[string]*botWorkerLease),
		blocked: make(map[string]credentialBlock),
		panics:  make(map[string]int),
	}
}

type loginPolicy struct {
	MaxConcurrent int
	StartInterval time.Duration
	InitialDelay  time.Duration
	BackoffMin    time.Duration
	BackoffMax    time.Duration
	StableAfter   time.Duration
}

func loginPolicyFromCode() loginPolicy {
	policy := loginPolicy{
		MaxConcurrent: 4,
		StartInterval: 500 * time.Millisecond,
		BackoffMin:    5 * time.Second,
		BackoffMax:    5 * time.Minute,
		StableAfter:   2 * time.Minute,
	}
	baseInterval := policy.StartInterval
	policy.MaxConcurrent = shardFleetInt(policy.MaxConcurrent)
	policy.StartInterval = shardFleetInterval(policy.StartInterval)
	policy.InitialDelay = baseInterval * time.Duration(runtimeShardBudgetIndex)
	return policy
}

type loginAdmission struct {
	slots    chan struct{}
	interval time.Duration
	mu       sync.Mutex
	next     time.Time
}

func newLoginAdmission(maxConcurrent int, interval time.Duration, initialDelay ...time.Duration) *loginAdmission {
	admission := &loginAdmission{slots: make(chan struct{}, maxConcurrent), interval: interval}
	if len(initialDelay) > 0 && initialDelay[0] > 0 {
		admission.next = time.Now().Add(initialDelay[0])
	}
	return admission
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
	hash := fnv.New32a()
	_, _ = fmt.Fprintf(hash, "%s:%d", strings.ToLower(username), failures)
	spread := delay / 4
	if delay >= policy.BackoffMax {
		// Saturated retries must remain spread out. Returning the exact maximum
		// synchronized every disconnected worker into a five-minute reconnect wave.
		delay = policy.BackoffMax
		spread = delay / 4
		if spread > 0 {
			delay -= spread
			delay += time.Duration(uint64(hash.Sum32()) % uint64(spread+1))
		}
		return delay
	}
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
	active := make(map[string]struct{}, len(controller.active))
	for username := range controller.active {
		active[username] = struct{}{}
	}
	controller.mu.RUnlock()
	probeAdmission, probeAllowed, probeErr := acquireProcessLease(
		controller.leaseScope, botStartAdmissionIdentity)
	if probeErr != nil {
		return nil, fmt.Errorf("acquire account-state probe admission: %w", probeErr)
	}
	if probeAllowed {
		defer probeAdmission.Close()
	}
	for _, account := range metadata {
		state := "idle"
		usernameKey := strings.ToLower(account.Username)
		if _, found := active[usernameKey]; found || !probeAllowed ||
			processLeaseInUse(controller.leaseScope, "account:"+usernameKey) {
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
	if owner, _ := controller.partition.ownerUsername(credential.Username); owner != controller.partition.config.Index {
		return controller.forwardAdmin(ctx, owner, "/v1/bots/login", map[string]string{"role": credential.RoleName})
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
	if owner, _ := controller.partition.ownerUsername(credential.Username); owner != controller.partition.config.Index {
		return controller.forwardAdmin(ctx, owner, "/v1/bots/login", map[string]string{"role": credential.RoleName})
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
	if owner, _ := controller.partition.ownerUsername(credential.Username); owner != controller.partition.config.Index {
		return controller.forwardAdmin(ctx, owner, "/v1/bots/login", map[string]string{"role": credential.RoleName})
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

type credentialStartOutcome uint8

const (
	credentialStartDeferred credentialStartOutcome = iota
	credentialStartStarted
	credentialStartAlreadyActive
)

// StartBatch gọi lên count bot, LÀM TRÒN LÊN tới bội của một PT.
//
// Số lượng do admin điền tay, không còn danh sách trắng: yêu cầu vận hành
// 19/08/2026 là "gọi theo PT và số lượng (dạng điền số)". Khoảng đóng
// 1..maxConfiguredBots an toàn ngang danh sách trắng cũ vì trần giấy phép vẫn
// chặn lần nữa trong startSelection; ở đây chỉ cần chặn số rác.
//
// Không bao giờ cắt giữa một PT: bốn con lẻ của PT cuối không ghép thành đội
// được, và mọi thứ đang test — lập tộc, lập bang, bám đội trưởng — đều chạy
// theo tổ đội.
func (controller *botController) StartBatch(ctx context.Context, count int) (batchStartResult, error) {
	if err := ctx.Err(); err != nil {
		return batchStartResult{}, err
	}
	teams, err := teamsForBotCount(count)
	if err != nil {
		return batchStartResult{}, err
	}
	return controller.startBalancedTeams(ctx, teams, fmt.Sprintf("batch_%d", count), count)
}

// StartTeams gọi lên trọn vẹn N PT, chia đều giữa các bang đối địch.
//
// Chọn theo ĐƠN VỊ PT chứ không cắt N*6 phần tử đầu của catalog: thứ tự catalog
// do vault quyết định và không có gì bảo đảm nó gom đủ từng PT. Cắt theo số
// lượng có thể lấy 5/6 người của một PT, và PT thiếu người thì hỏng đúng những
// thứ đang cần test — lập tộc, bám đội trưởng, đánh nhau theo đội.
//
// Phần chia bang và thứ tự ưu tiên tộc trưởng nằm ở selectBalancedTeams.
func (controller *botController) StartTeams(ctx context.Context, teams int) (batchStartResult, error) {
	if err := ctx.Err(); err != nil {
		return batchStartResult{}, err
	}
	return controller.startBalancedTeams(ctx, teams,
		fmt.Sprintf("teams_%d", teams), teams*configuredTeamSize)
}

// startBalancedTeams là đường chung của StartBatch và StartTeams.
func (controller *botController) startBalancedTeams(ctx context.Context, teams int,
	mode string, requested int) (batchStartResult, error) {

	selection, err := selectBalancedTeams(controller.vault.List(), teams)
	if err != nil {
		return batchStartResult{}, err
	}
	if selection.skippedPartial > 0 {
		fmt.Fprintf(stderrTarget, "BOT_TEAM_SELECT_WARN skipped_partial_teams=%d selected_teams=%d\n",
			selection.skippedPartial, selection.teamCount())
	}
	fmt.Printf("BOT_TEAM_SELECT_OK requested=%d teams=%d bots=%d tongs=%d leader_teams=%d split=%s\n",
		requested, selection.teamCount(), len(selection.accounts),
		len(selection.tongOrder), selection.leaderTeams, selection.summary())

	return controller.startSelection(ctx, len(selection.accounts), mode, true, false, selection.accounts...)
}

// isBotKinOrTongLeader cho biết một tài khoản có phải Tộc trưởng (hoặc Bang
// chủ — bang chủ trong data luôn đồng thời là tộc trưởng của tộc mình) không.
//
// Không dùng KinLeaderOffice để nhận diện: cột "Tộc trưởng" trong data ghi
// "Tên (chức vụ)" — tên là tộc trưởng của TỘC đó, chức vụ là chức vụ của
// TÊN đó. Mọi thành viên cùng tộc đều thấy cột y hệt, nên chỉ tài khoản nào
// có RoleName khớp chính xác cái tên trong cột mới là tộc trưởng thật.
func isBotKinOrTongLeader(account accountvault.Account) bool {
	leaderName := strings.TrimSpace(account.KinLeaderName)
	return leaderName != "" &&
		strings.EqualFold(strings.TrimSpace(account.RoleName), leaderName)
}

// StartLeaderTeams gọi lên trọn vẹn PT của mọi Tộc trưởng và Bang chủ trong
// catalog — mục "Gọi PT Tộc trưởng / Bang chủ" của Thẻ Admin, để test tính
// năng bang hội/gia tộc. Đội nào có ít nhất một thành viên là tộc trưởng hoặc
// bang chủ thì cả sáu người của PT đó được chọn (vì lập tộc/bang cần cả PT).
func (controller *botController) StartLeaderTeams(ctx context.Context) (batchStartResult, error) {
	if err := ctx.Err(); err != nil {
		return batchStartResult{}, err
	}

	metadata := controller.vault.List()
	byTeam := make(map[uint16][]accountvault.Account, len(metadata))
	leaderTeams := make(map[uint16]struct{})
	for _, account := range metadata {
		if account.TeamNumber == 0 {
			continue
		}
		byTeam[account.TeamNumber] = append(byTeam[account.TeamNumber], account)
		if isBotKinOrTongLeader(account) {
			leaderTeams[account.TeamNumber] = struct{}{}
		}
	}
	if len(leaderTeams) == 0 {
		return batchStartResult{}, fmt.Errorf("%w: catalog không có tộc trưởng hoặc bang chủ nào",
			adminapi.ErrConflict)
	}

	numbers := make([]uint16, 0, len(leaderTeams))
	for number := range leaderTeams {
		numbers = append(numbers, number)
	}
	sort.Slice(numbers, func(left, right int) bool { return numbers[left] < numbers[right] })

	selected := make([]accountvault.Account, 0, len(leaderTeams)*configuredTeamSize)
	skippedPartial := 0
	for _, number := range numbers {
		members := byTeam[number]
		if len(members) != configuredTeamSize {
			// PT thiếu người trong catalog là lỗi cấu hình, không chặn cả lệnh
			// — báo qua log để sửa data.
			skippedPartial++
			continue
		}
		sort.Slice(members, func(left, right int) bool {
			return members[left].TeamPosition < members[right].TeamPosition
		})
		selected = append(selected, members...)
	}
	if len(selected) == 0 {
		return batchStartResult{}, fmt.Errorf("%w: không có PT nào của tộc trưởng/bang chủ đủ %d người",
			adminapi.ErrConflict, configuredTeamSize)
	}
	if skippedPartial > 0 {
		fmt.Fprintf(stderrTarget, "BOT_LEADER_TEAM_SELECT_WARN skipped_partial_teams=%d selected_teams=%d\n",
			skippedPartial, len(selected)/configuredTeamSize)
	}
	fmt.Printf("BOT_LEADER_TEAM_SELECT_OK teams=%d bots=%d first_team=%d last_team=%d\n",
		len(selected)/configuredTeamSize, len(selected), selected[0].TeamNumber, selected[len(selected)-1].TeamNumber)

	return controller.startSelection(ctx, len(selected),
		fmt.Sprintf("leader_teams_%d", len(selected)), true, false, selected...)
}

// StartLeaderTeam gọi lên trọn vẹn MỘT PT theo tên đội trưởng admin điền.
//
// "Đội trưởng" ở đây là NGƯỜI ĐỨNG ĐẦU PT TRONG DATA (TeamPosition = 1), không
// phải đội trưởng của một PT server đang tồn tại: mục này để GỌI người lên, mà
// người chưa online thì chưa có PT server nào để tra. Nếu admin gõ tên một
// thành viên bất kỳ của PT thì vẫn nhận ra được — tra theo TeamNumber của người
// đó — nhưng tên phải khớp chính xác một vai trong data.
func (controller *botController) StartLeaderTeam(ctx context.Context, role string) (batchStartResult, error) {
	if err := ctx.Err(); err != nil {
		return batchStartResult{}, err
	}
	role = strings.TrimSpace(role)
	if role == "" {
		return batchStartResult{}, adminapi.ErrConflict
	}

	metadata := controller.vault.List()
	teamNumber := uint16(0)
	for _, account := range metadata {
		if strings.EqualFold(strings.TrimSpace(account.RoleName), role) {
			teamNumber = account.TeamNumber
			break
		}
	}
	if teamNumber == 0 {
		fmt.Fprintf(stderrTarget, "BOT_LEADER_TEAM_NOT_FOUND role=%q\n", role)
		return batchStartResult{}, adminapi.ErrNotFound
	}

	members := make([]accountvault.Account, 0, configuredTeamSize)
	for _, account := range metadata {
		if account.TeamNumber == teamNumber {
			members = append(members, account)
		}
	}
	if len(members) == 0 {
		return batchStartResult{}, adminapi.ErrNotFound
	}
	sort.Slice(members, func(left, right int) bool {
		return members[left].TeamPosition < members[right].TeamPosition
	})
	fmt.Printf("BOT_LEADER_TEAM_SELECT_OK role=%s team=%d bots=%d\n",
		role, teamNumber, len(members))
	return controller.startSelection(ctx, len(members),
		fmt.Sprintf("leader_team_%d", teamNumber), true, false, members...)
}

// StartMore gọi THÊM count bot, chỉ chọn trong số đang OFFLINE.
//
// Khác StartBatch ở đúng một điểm quan trọng: StartBatch chia lại từ đầu toàn
// bộ catalog, nên gọi "thêm 50" khi đã có 200 con online chỉ trả về những con
// đã online sẵn và không thêm được ai. Ở đây loại trước những PT đã online đủ
// người rồi mới chia, nên count là số bot THẬT SỰ được gọi thêm.
//
// Phép chia bang và thứ tự ưu tiên tộc trưởng dùng chung selectBalancedTeams,
// nên đợt gọi thêm rơi vào đúng những bang mà đợt trước đã dựng — không sinh ra
// một bang thứ bảy chỉ có vài PT lẻ.
//
// Số bot thực tế được làm tròn LÊN tới bội của sáu gần nhất: một PT thiếu người
// thì hỏng cả phần lập tộc lẫn phần đánh theo đội.
func (controller *botController) StartMore(ctx context.Context, count int) (batchStartResult, error) {
	if err := ctx.Err(); err != nil {
		return batchStartResult{}, err
	}
	if count < 1 || count > controlqueue.MaxLoginMore {
		return batchStartResult{}, adminapi.ErrConflict
	}
	teams, err := teamsForBotCount(count)
	if err != nil {
		return batchStartResult{}, err
	}
	offlineTeam := func(bucket teamBucket) bool {
		for _, member := range bucket.members {
			if !controller.roleActive(member) {
				return true
			}
		}
		return false
	}
	selection, err := selectBalancedTeamsWhere(controller.vault.List(), teams, offlineTeam)
	if err != nil {
		return batchStartResult{}, err
	}
	fmt.Printf("BOT_LOGIN_MORE_SELECT_OK requested=%d selected=%d teams=%d tongs=%d leader_teams=%d split=%s skipped_partial_teams=%d\n",
		count, len(selection.accounts), selection.teamCount(), len(selection.tongOrder),
		selection.leaderTeams, selection.summary(), selection.skippedPartial)
	return controller.startSelection(ctx, len(selection.accounts),
		fmt.Sprintf("login_more_%d", count), false, false, selection.accounts...)
}

// roleActive cho biết một vai đang có phiên sống trong tiến trình này.
func (controller *botController) roleActive(account accountvault.Account) bool {
	if controller == nil {
		return false
	}
	if !controller.partition.ownsUsername(account.Username) {
		// Không thuộc shard này thì không biết chắc; coi như đang chạy để lần gọi
		// thêm không giẫm lên phần việc của shard khác.
		return true
	}
	credential, found := controller.vault.FindUsername(account.Username)
	if !found {
		return false
	}
	controller.mu.RLock()
	_, active := controller.active[strings.ToLower(credential.Username)]
	controller.mu.RUnlock()
	return active
}

// kinStatusReportFileName la ten tep bao cao cua muc Kiem tra.
const kinStatusReportFileName = "statusKinServer.txt"

// runtimeKinStatusDirectory tra ve dung thu muc log ma botlog dang ghi vao, de
// bao cao nam canh bots.log thay vi canh file .exe.
//
// Lap lai dung quy tac cua botlog.configFromEnvironment: BOT_LOG_DIR neu co,
// khong thi <thu muc exe>/logs. Khong goi thang vao botlog vi quy tac do la chi
// tiet noi bo cua goi ghi log, khong phai API.
func runtimeKinStatusDirectory() string {
	if directory := strings.TrimSpace(os.Getenv("BOT_LOG_DIR")); directory != "" {
		return directory
	}
	if executable, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(executable), "logs")
	}
	return "logs"
}

// InviteRoleToKin bảo tộc trưởng của một tộc mời MỘT nhân vật cụ thể.
//
// Tên nhân vật được mời lấy từ cột AdminRole của dòng lệnh, tức chính tên nhân
// vật đang cầm Thẻ Admin. Đó là cách duy nhất an toàn: Lua đã ký tên đó vào
// dòng lệnh, còn Go thì không có bảng tra PlayerID -> tên cho nhân vật ngoài
// catalog bot, và đoán bừa một cái tên sẽ bị Kin:InviteAdd_GS1 từ chối im lặng.
func (controller *botController) InviteRoleToKin(ctx context.Context, target, roleName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if runtimeCoordinator == nil {
		return adminapi.ErrConflict
	}
	playerID, kinName, err := controlqueue.ParseKinInviteTarget(target)
	if err != nil {
		return fmt.Errorf("%w: %v", adminapi.ErrConflict, err)
	}
	if err := runtimeCoordinator.RequestManualKinInvite(kinName, playerID, roleName, roleName); err != nil {
		fmt.Fprintf(stderrTarget, "KIN_MANUAL_INVITE_REJECT kin=%q player_id=%d role=%q error=%q\n",
			kinName, playerID, roleName, clean(err))
		return adminapi.ErrNotFound
	}
	fmt.Printf("KIN_MANUAL_INVITE_QUEUED kin=%q player_id=%d role=%q\n", kinName, playerID, roleName)
	return nil
}

// WriteKinStatus ghi tệp kiểm tra tộc/bang statusKinServer.txt.
//
// Đặt cạnh log của tiến trình bot chứ không cạnh bot-control: đây là BÁO CÁO để
// người đọc, không phải một kênh trao đổi Go<->Lua, và trộn nó vào thư mục hàng
// đợi sẽ làm mấy vòng quét tệp ở đó phải bỏ qua thêm một tên nữa.
func (controller *botController) WriteKinStatus(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if runtimeCoordinator == nil {
		return adminapi.ErrConflict
	}
	report := runtimeCoordinator.KinStatusReport(time.Now())
	// Nhiều shard thì mỗi shard ghi tệp riêng.
	//
	// Coordinator chỉ biết những vai mà CHÍNH tiến trình này đang giữ, nên ghi
	// chung một tên là shard sau xoá mất báo cáo của shard trước và admin đọc
	// được đúng một phần dữ liệu mà không có gì báo là đang thiếu.
	name := kinStatusReportFileName
	if controller.partition.config.Count > 1 {
		name = fmt.Sprintf("statusKinServer.shard-%02d-of-%02d.txt",
			controller.partition.config.Index, controller.partition.config.Count)
	}
	path := filepath.Join(runtimeKinStatusDirectory(), name)
	if err := os.WriteFile(path, []byte(report), 0o600); err != nil {
		fmt.Fprintf(stderrTarget, "KIN_STATUS_WRITE_ERROR path=%q error=%q\n", path, clean(err))
		return err
	}
	fmt.Printf("KIN_STATUS_WRITE_OK path=%q bytes=%d\n", path, len(report))
	return nil
}

// SetRally bật/tắt chế độ tập kết PK cho toàn tiến trình.
//
// Không đụng tới đăng nhập: lệnh này chỉ đổi một cờ mà các phiên ĐANG SỐNG đọc
// ở nhịp Tick kế tiếp, rồi tự dịch chuyển sang bản đồ chiến trường. Bot đang
// offline thì không bị gọi lên ở đây — muốn thêm quân phải gọi PT trước.
func (controller *botController) SetRally(ctx context.Context, target string, enable bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if target != controlqueue.RallyTargetHanThuy {
		return adminapi.ErrConflict
	}
	now := time.Now()
	rally := botbehavior.ProcessRally()
	if !enable {
		generation := rally.Disable(now)
		fmt.Printf("BOT_RALLY_STOP target=%s generation=%d\n", target, generation)
		return nil
	}
	if !runtimeBehavior.CombatShadow || !runtimeBehavior.CombatCast {
		fmt.Printf("BOT_RALLY_REJECT target=%s reason=behavior_profile_disabled profile=%s\n",
			target, botbehavior.BehaviorProfileEventRollout)
		return adminapi.ErrConflict
	}
	generation := rally.Enable(botbehavior.RallyMapHanThuy, now)
	fmt.Printf("BOT_RALLY_START target=%s map_id=%d generation=%d\n",
		target, botbehavior.RallyMapHanThuy, generation)
	return nil
}

func (controller *botController) StartWorldBossTest(ctx context.Context, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if target != controlqueue.WorldBossTestTruongThienDuc {
		return adminapi.ErrConflict
	}
	botbehavior.StartWorldBossTestTruongThienDuc()
	fmt.Printf("BOT_WORLD_BOSS_TEST_START target=%s map_id=114 x=1896 y=3392 combat=false\n", target)
	return nil
}

// StartAll gọi TOÀN BỘ tài khoản trong catalog lên, không giới hạn ở một mốc
// cố định như StartBatch.
func (controller *botController) StartAll(ctx context.Context) (batchStartResult, error) {
	if err := ctx.Err(); err != nil {
		return batchStartResult{}, err
	}
	return controller.startSelection(ctx, len(controller.vault.List()), "batch_all", false, true)
}

const configuredTeamSize = 6

type organizationSeedSelection struct {
	accounts          []accountvault.Account
	tongName          string
	kinNames          []string
	fullTeamNumbers   []uint16
	partialTeamNumber uint16
}

// seed20FullKinTeams là số TỘC ĐẦY ĐỦ mà lô gieo 20 tài khoản dựng cho một bang.
//
// Cố ý KHÔNG dùng organization.Config.TongPartySize: hai con số đó chỉ tình cờ
// bằng nhau. TongPartySize là "cần bao nhiêu tộc trưởng trong PT lúc gọi
// CreateTong" (server chỉ đòi 1); còn con số này là hình dạng của lô gieo —
// 3 tộc × 6 người + 1 cặp tộc trưởng = 20 tài khoản.
const seed20FullKinTeams = 3

func selectOrganizationSeed20(metadata []accountvault.Account) (organizationSeedSelection, error) {
	config := organizationConfigFromCode()
	if config.KinPartySize < 1 || config.KinPartySize > 2 {
		return organizationSeedSelection{}, fmt.Errorf("%w: batch 20 requires KinPartySize in 1..2",
			adminapi.ErrConflict)
	}
	if config.TongKinCap != seed20FullKinTeams+1 {
		return organizationSeedSelection{}, fmt.Errorf("%w: batch 20 requires TongKinCap == %d",
			adminapi.ErrConflict, seed20FullKinTeams+1)
	}
	if remaining := 20 - seed20FullKinTeams*configuredTeamSize; remaining != 2 {
		return organizationSeedSelection{}, fmt.Errorf("%w: batch 20 cannot seed %d full Tong teams",
			adminapi.ErrConflict, seed20FullKinTeams)
	}

	ordered := append([]accountvault.Account(nil), metadata...)
	sort.SliceStable(ordered, func(left, right int) bool {
		if ordered[left].Sequence != ordered[right].Sequence {
			return ordered[left].Sequence < ordered[right].Sequence
		}
		return strings.ToLower(ordered[left].Username) < strings.ToLower(ordered[right].Username)
	})
	leaders := make([]accountvault.Account, 0)
	for _, account := range ordered {
		if account.TeamPosition == 1 && account.TongName != "" && account.KinName != "" &&
			account.KinLeaderName != "" && strings.EqualFold(account.RoleName, account.KinLeaderName) {
			leaders = append(leaders, account)
		}
	}

	for _, master := range leaders {
		if master.KinLeaderOffice != accounts.TongOfficeMaster {
			continue
		}
		masterTeam, ok := completeConfiguredTeam(ordered, master)
		if !ok {
			continue
		}

		selection := organizationSeedSelection{
			tongName:        master.TongName,
			kinNames:        []string{master.KinName},
			fullTeamNumbers: []uint16{master.TeamNumber},
		}
		fullTeams := [][]accountvault.Account{masterTeam}
		usedKins := map[string]struct{}{strings.ToLower(master.KinName): {}}
		for _, leader := range leaders {
			if len(selection.fullTeamNumbers) >= seed20FullKinTeams {
				break
			}
			kinKey := strings.ToLower(leader.KinName)
			if !strings.EqualFold(leader.TongName, master.TongName) {
				continue
			}
			if _, used := usedKins[kinKey]; used {
				continue
			}
			team, complete := completeConfiguredTeam(ordered, leader)
			if !complete {
				continue
			}
			fullTeams = append(fullTeams, team)
			selection.kinNames = append(selection.kinNames, leader.KinName)
			selection.fullTeamNumbers = append(selection.fullTeamNumbers, leader.TeamNumber)
			usedKins[kinKey] = struct{}{}
		}
		if len(selection.fullTeamNumbers) != seed20FullKinTeams {
			continue
		}

		var partialPair []accountvault.Account
		for _, leader := range leaders {
			kinKey := strings.ToLower(leader.KinName)
			if !strings.EqualFold(leader.TongName, master.TongName) {
				continue
			}
			if _, used := usedKins[kinKey]; used {
				continue
			}
			pair, complete := configuredKinLeaderPair(ordered, leader)
			if !complete {
				continue
			}
			partialPair = pair
			selection.kinNames = append(selection.kinNames, leader.KinName)
			selection.partialTeamNumber = leader.TeamNumber
			break
		}
		selection.accounts, ok = organizationSeedPriority(fullTeams, partialPair)
		if !ok {
			continue
		}
		if selection.partialTeamNumber == 0 || len(selection.kinNames) != config.TongKinCap ||
			len(selection.accounts) != 20 || !uniqueSelectedAccounts(selection.accounts) {
			continue
		}
		return selection, nil
	}

	return organizationSeedSelection{}, fmt.Errorf("%w: catalog cannot provide a deterministic 20-bot Tong seed",
		adminapi.ErrConflict)
}

func organizationSeedPriority(fullTeams [][]accountvault.Account,
	partialPair []accountvault.Account) ([]accountvault.Account, bool) {
	if len(fullTeams) == 0 || len(partialPair) != 2 {
		return nil, false
	}
	result := append([]accountvault.Account(nil), fullTeams[0]...)
	pairs := make([][]accountvault.Account, len(fullTeams))
	for index := 1; index < len(fullTeams); index++ {
		if len(fullTeams[index]) != configuredTeamSize {
			return nil, false
		}
		pair, ok := configuredKinLeaderPair(fullTeams[index], fullTeams[index][0])
		if !ok {
			return nil, false
		}
		pairs[index] = pair
		result = append(result, pair...)
	}
	for index := 1; index < len(fullTeams); index++ {
		pairMembers := map[string]struct{}{}
		for _, account := range pairs[index] {
			pairMembers[strings.ToLower(account.Username)] = struct{}{}
		}
		for _, account := range fullTeams[index] {
			if _, paired := pairMembers[strings.ToLower(account.Username)]; !paired {
				result = append(result, account)
			}
		}
	}
	result = append(result, partialPair...)
	return result, true
}

func completeConfiguredTeam(metadata []accountvault.Account, leader accountvault.Account) ([]accountvault.Account, bool) {
	if leader.TeamNumber == 0 || leader.TeamPosition != 1 {
		return nil, false
	}
	team := make([]accountvault.Account, 0, configuredTeamSize)
	for _, account := range metadata {
		if account.TeamNumber != leader.TeamNumber {
			continue
		}
		if !strings.EqualFold(account.TongName, leader.TongName) ||
			!strings.EqualFold(account.KinName, leader.KinName) {
			return nil, false
		}
		team = append(team, account)
	}
	if len(team) != configuredTeamSize {
		return nil, false
	}
	sort.SliceStable(team, func(left, right int) bool {
		return team[left].TeamPosition < team[right].TeamPosition
	})
	for index, account := range team {
		if int(account.TeamPosition) != index+1 {
			return nil, false
		}
	}
	if !strings.EqualFold(team[0].Username, leader.Username) {
		return nil, false
	}
	return team, true
}

func configuredKinLeaderPair(metadata []accountvault.Account, leader accountvault.Account) ([]accountvault.Account, bool) {
	if leader.KinAssistantName == "" {
		return nil, false
	}
	for _, account := range metadata {
		if account.TeamNumber != leader.TeamNumber ||
			!strings.EqualFold(account.TongName, leader.TongName) ||
			!strings.EqualFold(account.KinName, leader.KinName) ||
			!strings.EqualFold(account.RoleName, leader.KinAssistantName) {
			continue
		}
		pair := []accountvault.Account{leader, account}
		sort.SliceStable(pair, func(left, right int) bool {
			return pair[left].Sequence < pair[right].Sequence
		})
		return pair, true
	}
	return nil, false
}

func uniqueSelectedAccounts(metadata []accountvault.Account) bool {
	seen := make(map[string]struct{}, len(metadata))
	for _, account := range metadata {
		key := strings.ToLower(strings.TrimSpace(account.Username))
		if key == "" {
			return false
		}
		if _, duplicate := seen[key]; duplicate {
			return false
		}
		seen[key] = struct{}{}
	}
	return true
}

// selectOrganizationCompleteBatch prevents a sequential catalog slice from
// cutting the founding roster at exactly the roles needed by Kin/Tong rituals.
// Every selected Kin leader brings the whole configured team (including the
// assistant); remaining slots retain stable catalog order.
func selectOrganizationCompleteBatch(metadata []accountvault.Account, count int) ([]accountvault.Account, error) {
	if count <= 0 || count > len(metadata) {
		return nil, fmt.Errorf("%w: invalid organization-aware batch size %d", adminapi.ErrConflict, count)
	}
	ordered := append([]accountvault.Account(nil), metadata...)
	sort.SliceStable(ordered, func(left, right int) bool {
		if ordered[left].Sequence != ordered[right].Sequence {
			return ordered[left].Sequence < ordered[right].Sequence
		}
		return strings.ToLower(ordered[left].Username) < strings.ToLower(ordered[right].Username)
	})

	leaders := make([]accountvault.Account, 0)
	for _, account := range ordered {
		if account.TeamPosition == 1 && account.KinName != "" && account.TongName != "" &&
			account.KinLeaderName != "" && strings.EqualFold(account.RoleName, account.KinLeaderName) {
			leaders = append(leaders, account)
		}
	}
	sort.SliceStable(leaders, func(left, right int) bool {
		if leaders[left].KinLeaderOffice != leaders[right].KinLeaderOffice {
			return leaders[left].KinLeaderOffice > leaders[right].KinLeaderOffice
		}
		return leaders[left].Sequence < leaders[right].Sequence
	})

	selected := make([]accountvault.Account, 0, count)
	seen := make(map[string]struct{}, count)
	selectedTeams := make(map[uint16]struct{})
	appendAccount := func(account accountvault.Account) {
		key := strings.ToLower(strings.TrimSpace(account.Username))
		if key == "" {
			return
		}
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		selected = append(selected, account)
	}

	for _, leader := range leaders {
		if _, exists := selectedTeams[leader.TeamNumber]; exists {
			continue
		}
		team, complete := completeConfiguredTeam(ordered, leader)
		if !complete {
			return nil, fmt.Errorf("%w: Kin leader %s has no complete configured team",
				adminapi.ErrConflict, leader.RoleName)
		}
		if len(selected)+len(team) > count {
			break
		}
		for _, account := range team {
			appendAccount(account)
		}
		selectedTeams[leader.TeamNumber] = struct{}{}
	}
	for _, account := range ordered {
		if len(selected) >= count {
			break
		}
		appendAccount(account)
	}
	if len(selected) != count || !uniqueSelectedAccounts(selected) {
		return nil, fmt.Errorf("%w: cannot build a unique organization-aware batch of %d",
			adminapi.ErrConflict, count)
	}
	return selected, nil
}

func logOrganizationSeed(selection organizationSeedSelection, selected []accountvault.Account, requested int) {
	sequences := make([]string, 0, len(selected))
	for _, account := range selected {
		sequences = append(sequences, strconv.FormatUint(uint64(account.Sequence), 10))
	}
	fullTeams := make([]string, 0, len(selection.fullTeamNumbers))
	for _, teamNumber := range selection.fullTeamNumbers {
		fullTeams = append(fullTeams, strconv.FormatUint(uint64(teamNumber), 10))
	}
	fmt.Printf("BOT_BATCH_ORG_SEED requested=%d selected=%d tong=%s kins=%s full_teams=%s partial_team=%d sequences=%s\n",
		requested, len(selected), selection.tongName, strings.Join(selection.kinNames, ","), strings.Join(fullTeams, ","),
		selection.partialTeamNumber, strings.Join(sequences, ","))
}

func (controller *botController) reserveSelectionAccountLeases(
	credentials []accountvault.Credential) ([]*processLease, error) {
	leases := make([]*processLease, len(credentials))
	controller.mu.Lock()
	for index, credential := range credentials {
		usernameKey := strings.ToLower(credential.Username)
		if _, active := controller.active[usernameKey]; active {
			continue
		}
		lease, acquired, err := acquireProcessLease(controller.leaseScope, "account:"+usernameKey)
		if err != nil {
			controller.mu.Unlock()
			_ = closeProcessLeases(leases)
			return nil, fmt.Errorf("reserve account lease for %s: %w", credential.Username, err)
		}
		if acquired {
			leases[index] = lease
		}
	}
	controller.mu.Unlock()
	return leases, nil
}

func closeProcessLeases(leases []*processLease) error {
	var first error
	for _, lease := range leases {
		if lease == nil {
			continue
		}
		if err := lease.Close(); first == nil && err != nil {
			first = err
		}
	}
	return first
}

// startSelection khởi động một tập tài khoản. explicit khác rỗng nghĩa là danh
// sách đã được chọn sẵn (gọi theo PT) và không được cắt bớt theo count.
func (controller *botController) startSelection(ctx context.Context, count int, mode string,
	exactCount, preferOrganizationSeed bool, explicit ...accountvault.Account) (batchStartResult, error) {
	startAdmission, acquired, admissionErr := acquireProcessLease(
		controller.leaseScope, botStartAdmissionIdentity)
	if admissionErr != nil {
		return batchStartResult{}, fmt.Errorf("acquire bot start admission: %w", admissionErr)
	}
	if !acquired {
		return batchStartResult{}, errBotStartAdmissionBusy
	}
	defer startAdmission.Close()

	metadata := controller.vault.List()
	_, maxBots, err := effectiveRuntimeBotQuota()
	if err != nil {
		return batchStartResult{}, err
	}
	if exactCount && count > int(maxBots) {
		return batchStartResult{}, adminapi.ErrConflict
	}
	selectedCount := count
	if selectedCount > int(maxBots) {
		selectedCount = int(maxBots)
	}
	if selectedCount > len(metadata) {
		selectedCount = len(metadata)
	}
	selectedMetadata := metadata[:selectedCount]
	useOrganizationSeed := preferOrganizationSeed && selectedCount <= 20
	useOrganizationCompleteBatch := preferOrganizationSeed && selectedCount > 20
	if useOrganizationSeed {
		seed, selectErr := selectOrganizationSeed20(metadata)
		if selectErr != nil {
			return batchStartResult{}, selectErr
		}
		selectedMetadata = seed.accounts[:selectedCount]
		logOrganizationSeed(seed, selectedMetadata, count)
	} else if useOrganizationCompleteBatch {
		selection, selectErr := selectOrganizationCompleteBatch(metadata, selectedCount)
		if selectErr != nil {
			return batchStartResult{}, selectErr
		}
		selectedMetadata = selection
		fmt.Printf("BOT_BATCH_ORG_COMPLETE requested=%d selected=%d\n", count, len(selectedMetadata))
	}
	if len(explicit) > 0 {
		// Lựa chọn theo PT đã chốt danh sách tài khoản từ trước; trần quota vẫn
		// áp dụng, nhưng không được cắt giữa một PT.
		selectedMetadata = explicit
		if len(selectedMetadata) > int(maxBots) {
			return batchStartResult{}, fmt.Errorf("%w: %d bot vượt trần %d",
				adminapi.ErrConflict, len(selectedMetadata), maxBots)
		}
	}
	result := batchStartResult{Requested: count, Selected: len(selectedMetadata)}
	credentials := make([]accountvault.Credential, 0, len(selectedMetadata))
	for _, account := range selectedMetadata {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if !controller.partition.ownsUsername(account.Username) {
			continue
		}
		credential, found := controller.vault.FindUsername(account.Username)
		if !found {
			result.Missing++
			logLoginError(account.Username, account.RoleName, "catalog_lookup", accountvault.ErrAccountNotFound)
			continue
		}
		credentials = append(credentials, credential)
	}
	if result.Missing > 0 {
		return result, fmt.Errorf("%w: selection is missing %d catalog credentials",
			adminapi.ErrConflict, result.Missing)
	}
	if (useOrganizationSeed || useOrganizationCompleteBatch) && len(credentials) > 0 &&
		(controller.partition.config.Affinity != shardAffinityOrganization || runtimeCoordinator == nil) {
		return result, fmt.Errorf("%w: organization seed requires organization shard affinity and coordinator",
			adminapi.ErrConflict)
	}
	reservedAccounts, accountReserveErr := controller.reserveSelectionAccountLeases(credentials)
	if accountReserveErr != nil {
		return result, accountReserveErr
	}
	defer func() {
		_ = closeProcessLeases(reservedAccounts)
	}()
	neededSlots := 0
	for _, lease := range reservedAccounts {
		if lease != nil {
			neededSlots++
		}
	}
	reservedQuota, reserveErr := reserveBotQuotaLeases(neededSlots)
	if reserveErr != nil {
		if errors.Is(reserveErr, licenseguard.ErrBotLimitExceeded) {
			return result, fmt.Errorf("%w: cannot reserve %d bot slots for selection",
				adminapi.ErrConflict, neededSlots)
		}
		return result, fmt.Errorf("reserve %d bot slots for selection: %w", neededSlots, reserveErr)
	}
	defer func() {
		_ = closeBotQuotaLeases(reservedQuota)
	}()

	desiredUsernames := make([]string, 0, len(credentials))
	for _, credential := range credentials {
		desiredUsernames = append(desiredUsernames, credential.Username)
	}
	if err := controller.desired.MarkMany(desiredUsernames); err != nil {
		return result, fmt.Errorf("persist batch desired-active set: %w", err)
	}

	quotaIndex := 0
	for index, credential := range credentials {
		if reservedAccounts[index] == nil {
			result.AlreadyActive++
			continue
		}
		if quotaIndex >= len(reservedQuota) {
			return result, fmt.Errorf("%w: batch quota reservation accounting is inconsistent",
				adminapi.ErrConflict)
		}
		outcome, accountConsumed, quotaConsumed, startErr := controller.startCredentialWithLeases(
			credential, mode, false, reservedAccounts[index], reservedQuota[quotaIndex], true)
		if accountConsumed {
			reservedAccounts[index] = nil
		}
		if quotaConsumed {
			reservedQuota[quotaIndex] = nil
		}
		quotaIndex++
		if startErr != nil {
			return result, startErr
		}
		switch outcome {
		case credentialStartStarted:
			result.Started++
		case credentialStartAlreadyActive:
			result.AlreadyActive++
		default:
			return result, errors.New("manual batch start was unexpectedly deferred")
		}
	}
	fmt.Printf("BOT_BATCH_START requested=%d selected=%d started=%d already_active=%d missing=%d\n",
		result.Requested, result.Selected, result.Started, result.AlreadyActive, result.Missing)
	return result, nil
}

func (controller *botController) startResolvedCredential(credential accountvault.Credential, mode string) error {
	outcome, err := controller.startCredential(credential, mode, false)
	if err != nil {
		return err
	}
	if outcome != credentialStartStarted {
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
			TongKimCamp:      credential.TongKimCamp,
			KinName:          credential.KinName,
			KinLeaderName:    credential.KinLeaderName,
			KinLeaderOffice:  credential.KinLeaderOffice,
			KinAssistantName: credential.KinAssistantName,
			RoleName:         credential.RoleName,
			Gender:           credential.Gender,
			Faction:          credential.Faction,
			Route:            credential.Route,
			HomeMapID:        credential.HomeMapID,
			HomeMapName:      credential.HomeMapName,
		},
	}
}

// The shared admission gate paces and bounds every Bishop/GS handshake. Batch
// workers join that gate directly instead of allocating hundreds of start timers.
func (controller *botController) startCredential(credential accountvault.Credential, mode string, automatic bool) (credentialStartOutcome, error) {
	startAdmission, acquired, admissionErr := acquireProcessLease(
		controller.leaseScope, botStartAdmissionIdentity)
	if admissionErr != nil {
		return credentialStartDeferred, fmt.Errorf("acquire bot start admission: %w", admissionErr)
	}
	if !acquired {
		if automatic {
			return credentialStartDeferred, nil
		}
		return credentialStartDeferred, errBotStartAdmissionBusy
	}
	defer startAdmission.Close()

	outcome, _, _, err := controller.startCredentialWithLeases(credential, mode, automatic, nil, nil, false)
	return outcome, err
}

// Caller holds botStartAdmissionIdentity while account and quota ownership move
// into the worker lease.
func (controller *botController) startCredentialWithLeases(credential accountvault.Credential, mode string,
	automatic bool, reservedAccount *processLease, reservedQuota *botQuotaLease,
	requireReserved bool) (credentialStartOutcome, bool, bool, error) {
	if !controller.partition.ownsCredential(credential) {
		return credentialStartDeferred, false, false, nil
	}
	usernameKey := strings.ToLower(credential.Username)
	if err := runtimeLicenseAllowed(); err != nil {
		fmt.Fprintf(os.Stderr, "LOGIN_LICENSE_BLOCK account=%s mode=%s error=%q\n",
			credential.Username, mode, clean(err))
		return credentialStartDeferred, false, false, fmt.Errorf("validate runtime license for %s: %w", credential.Username, err)
	}

	controller.mu.Lock()
	if _, active := controller.active[usernameKey]; active {
		controller.mu.Unlock()
		return credentialStartAlreadyActive, false, false, nil
	}
	if block, blocked := controller.blocked[usernameKey]; blocked {
		if automatic && (block.Permanent || time.Now().Before(block.Until)) {
			controller.mu.Unlock()
			return credentialStartDeferred, false, false, nil
		}
		delete(controller.blocked, usernameKey)
	}
	accountLease := reservedAccount
	accountConsumed := false
	if accountLease == nil && requireReserved {
		controller.mu.Unlock()
		return credentialStartDeferred, false, false, fmt.Errorf("%w: reserved account lease is missing for %s",
			adminapi.ErrConflict, credential.Username)
	}
	if accountLease == nil {
		var acquired bool
		var leaseErr error
		accountLease, acquired, leaseErr = acquireProcessLease(controller.leaseScope, "account:"+usernameKey)
		if leaseErr != nil || !acquired {
			controller.mu.Unlock()
			if leaseErr != nil {
				fmt.Fprintf(os.Stderr, "ACCOUNT_LEASE_ERROR account=%s error=%q\n", credential.Username, clean(leaseErr))
				return credentialStartDeferred, false, false, fmt.Errorf("acquire account lease for %s: %w", credential.Username, leaseErr)
			} else {
				fmt.Printf("ACCOUNT_LEASE_SKIP account=%s reason=owned_by_another_process\n", credential.Username)
			}
			return credentialStartAlreadyActive, false, false, nil
		}
	} else {
		accountConsumed = true
	}
	quotaLease := reservedQuota
	quotaConsumed := false
	if quotaLease == nil && requireReserved {
		_ = accountLease.Close()
		controller.mu.Unlock()
		return credentialStartDeferred, accountConsumed, false, fmt.Errorf("%w: reserved bot quota was exhausted before %s",
			adminapi.ErrConflict, credential.Username)
	}
	if quotaLease == nil {
		var quotaErr error
		quotaLease, quotaErr = acquireBotQuotaLease()
		if quotaErr != nil {
			_ = accountLease.Close()
			controller.mu.Unlock()
			fmt.Fprintf(os.Stderr, "LOGIN_LICENSE_QUOTA_BLOCK account=%s mode=%s error=%q\n",
				credential.Username, mode, clean(quotaErr))
			if errors.Is(quotaErr, licenseguard.ErrBotLimitExceeded) {
				return credentialStartDeferred, accountConsumed, false, fmt.Errorf("%w: machine bot quota is full", adminapi.ErrConflict)
			}
			return credentialStartDeferred, accountConsumed, false, fmt.Errorf("acquire bot quota for %s: %w", credential.Username, quotaErr)
		}
	} else {
		quotaConsumed = true
		if quotaErr := quotaLease.Allowed(); quotaErr != nil {
			_ = quotaLease.Close()
			_ = accountLease.Close()
			controller.mu.Unlock()
			return credentialStartDeferred, accountConsumed, true, fmt.Errorf("validate reserved bot quota for %s: %w",
				credential.Username, quotaErr)
		}
	}
	workerLease := &botWorkerLease{account: accountLease, quota: quotaLease}
	if err := controller.desired.Mark(usernameKey); err != nil {
		_ = workerLease.Close()
		controller.mu.Unlock()
		fmt.Fprintf(os.Stderr, "DESIRED_ACTIVE_SAVE_ERROR account=%s mode=%s error=%q\n",
			credential.Username, mode, clean(err))
		return credentialStartDeferred, accountConsumed, quotaConsumed, fmt.Errorf("persist desired-active for %s: %w", credential.Username, err)
	}
	controller.active[usernameKey] = workerLease
	controller.mu.Unlock()

	record := accountFromCredential(credential)
	go func() {
		defer func() {
			controller.mu.Lock()
			delete(controller.active, usernameKey)
			controller.mu.Unlock()
			_ = workerLease.Close()
		}()
		defer func() {
			if recovered := recover(); recovered != nil {
				controller.mu.Lock()
				controller.panics[usernameKey]++
				failures := controller.panics[usernameKey]
				delay := controller.policy.retryDelay(failures, usernameKey)
				controller.blocked[usernameKey] = credentialBlock{Until: time.Now().Add(delay)}
				controller.mu.Unlock()
				fmt.Fprintf(os.Stderr,
					"BOT_WORKER_PANIC account=%s role=%s mode=%s retry_seconds=%.3f panic=%q\n%s",
					record.Username, record.RoleName, mode, delay.Seconds(), recovered, debug.Stack())
			}
		}()
		failureStreak := 0
		roleCreateStreak := 0
		roleSelectStreak := 0
		for attempt := 1; ; attempt++ {
			if err := workerLease.quota.Allowed(); err != nil {
				fmt.Fprintf(os.Stderr,
					"RECONNECT_STOPPED account=%s attempt=%d reason=license_guard permanent=true error=%q\n",
					record.Username, attempt, clean(err))
				return
			}
			if !controller.admission.Acquire(controller.workerCtx) {
				return
			}
			var releaseOnce sync.Once
			releaseAdmission := func() {
				releaseOnce.Do(controller.admission.Release)
			}
			fmt.Printf("ACCOUNT_CONNECT_START account=%s attempt=%d mode=%s\n", record.Username, attempt, mode)
			result := runAccount(record, controller.port, controller.gameVersion, controller.nativePlace,
				workerLease.quota.Allowed,
				releaseAdmission,
				func() bool { return controller.handoff.Acquire(controller.workerCtx) },
				controller.handoff.Release)
			releaseAdmission()
			select {
			case <-controller.workerCtx.Done():
				return
			default:
			}
			if result.Permanent {
				controller.mu.Lock()
				controller.blocked[usernameKey] = credentialBlock{Permanent: true}
				controller.mu.Unlock()
				fmt.Fprintf(os.Stderr,
					"RECONNECT_STOPPED account=%s attempt=%d reason=%s permanent=true\n",
					record.Username, attempt, result.Reason)
				return
			}
			// Chỉ runAccount mới được kết luận một lần tạo nhân vật là hỏng vĩnh
			// viễn (createRoleFailurePermanent): reason_code=UNKNOWN nằm ngoài
			// danh sách đó vì server KHÔNG chỉ ra lỗi tên/tài khoản xác định nào.
			// Chặn vĩnh viễn sau ba lần như trước là tự đánh mất tài khoản cho cả
			// phiên. Retry ở đây đã bị chặn bởi backoff mũ có trần + jitter nên
			// không thành vòng lặp nóng.
			//
			// Nhưng thất bại tạo nhân vật lặp lại vẫn là việc người vận hành phải
			// biết, nên đếm và kêu to thay vì im lặng thử mãi.
			// Phiên cũ chưa dọn: thử lại dày và kêu to. Xem roleSelectStalePrefix.
			if strings.HasPrefix(result.Reason, roleSelectStalePrefix) {
				roleSelectStreak++
				if roleSelectStreak == roleSelectStaleWarnAfter {
					fmt.Fprintf(os.Stderr,
						"ROLE_SELECT_SESSION_STALE account=%s role=%s attempts=%d reason=%s hint=%q\n",
						record.Username, record.RoleName, roleSelectStreak, result.Reason,
						"GameServer vẫn giữ nhân vật ở trạng thái đang-trong-game, thường là dư âm của một GS vừa chết; bot tiếp tục thử lại mỗi 30 giây")
				}
			} else {
				roleSelectStreak = 0
			}
			if strings.HasPrefix(result.Reason, "role_create_") {
				roleCreateStreak++
				if roleCreateStreak == roleCreateWarnAfter {
					fmt.Fprintf(os.Stderr,
						"ROLE_CREATE_PERSISTENT_FAILURE account=%s role=%s attempts=%d reason=%s hint=%q\n",
						record.Username, record.RoleName, roleCreateStreak, result.Reason,
						"server từ chối tạo nhân vật nhiều lần mà không nêu lý do xác định; kiểm tra tên trong data_account rồi chạy lại tools/accountpack nếu vẫn lặp")
				}
				if roleCreateStreak >= roleCreateQuarantineAfter {
					until := time.Now().Add(roleCreateQuarantine)
					controller.mu.Lock()
					controller.blocked[usernameKey] = credentialBlock{Until: until}
					controller.mu.Unlock()
					fmt.Fprintf(os.Stderr,
						"ROLE_CREATE_QUARANTINED account=%s role=%s attempts=%d reason=%s until=%s\n",
						record.Username, record.RoleName, roleCreateStreak, result.Reason,
						until.Format(time.RFC3339))
					return
				}
			} else {
				roleCreateStreak = 0
			}
			if result.LoggedIn && result.Duration >= controller.policy.StableAfter {
				failureStreak = 0
				controller.mu.Lock()
				controller.panics[usernameKey] = 0
				controller.mu.Unlock()
			}
			failureStreak++
			delay := controller.policy.retryDelay(failureStreak, record.Username)
			// Trần riêng cho lớp "phiên cũ chưa dọn": đường lùi mũ chung đưa
			// khoảng cách lên gần bốn phút, mà cửa sổ vào lại chỉ mở sau vài chục
			// giây.
			if roleSelectStreak > 0 && delay > roleSelectStaleRetryCap {
				delay = roleSelectStaleRetryCap
			}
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
	return credentialStartStarted, accountConsumed, quotaConsumed, nil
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
	if owner, _ := controller.partition.ownerUsername(credential.Username); owner != controller.partition.config.Index {
		return controller.forwardAdmin(ctx, owner, "/v1/accounts/password", map[string]string{
			"username": credential.Username, "new_password": newPassword,
		})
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

func (controller *botController) RestoreDesired() int {
	if err := runtimeLicenseAllowed(); err != nil {
		fmt.Fprintf(os.Stderr, "DESIRED_ACTIVE_LICENSE_BLOCK error=%q\n", clean(err))
		return 0
	}
	started := 0
	for _, username := range controller.desired.List() {
		credential, found := controller.vault.FindUsername(username)
		if !found || !controller.partition.ownsCredential(credential) {
			continue
		}
		outcome, err := controller.startCredential(credential, "desired_restore", true)
		if err != nil {
			fmt.Fprintf(os.Stderr, "DESIRED_ACTIVE_RESTORE_ERROR account=%s error=%q\n",
				credential.Username, clean(err))
			continue
		}
		if outcome == credentialStartStarted {
			started++
		}
	}
	return started
}

func runDesiredReconciler(ctx context.Context, controller *botController) {
	if controller == nil {
		return
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if started := controller.RestoreDesired(); started > 0 {
				fmt.Printf("DESIRED_ACTIVE_RECONCILE started=%d shard=%d/%d\n", started,
					controller.partition.config.Index, controller.partition.config.Count)
			}
		}
	}
}

func (controller *botController) forwardAdmin(ctx context.Context, owner int, path string, payload any) error {
	if owner < 0 || owner >= controller.partition.config.Count || owner == controller.partition.config.Index {
		return adminapi.ErrNotFound
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	address := fmt.Sprintf("http://127.0.0.1:%d%s", controller.adminRoute.BasePort+owner, path)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if path == "/v1/accounts/password" {
		request.Method = http.MethodPut
	}
	request.Header.Set("Content-Type", "application/json")
	request.SetBasicAuth(controller.adminRoute.Username, controller.adminRoute.Password)
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("route admin request to shard %d: %w", owner, err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK, http.StatusAccepted:
		fmt.Printf("ADMIN_ROUTE_OK from_shard=%d to_shard=%d path=%s\n",
			controller.partition.config.Index, owner, path)
		return nil
	case http.StatusNotFound:
		return adminapi.ErrNotFound
	case http.StatusConflict:
		return adminapi.ErrConflict
	default:
		return fmt.Errorf("route admin request to shard %d returned HTTP %d", owner, response.StatusCode)
	}
}

func (controller *botController) ownsCommandTarget(action, target string) bool {
	var credential accountvault.Credential
	var found bool
	switch action {
	case controlqueue.ActionLoginAccount:
		resolved, _ := resolveLoginAccountUsername(target, controller.vault.List())
		if resolved != "" {
			credential, found = controller.vault.FindUsername(resolved)
		}
	case controlqueue.ActionLoginRole:
		credential, found = controller.vault.FindRole(target)
	case controlqueue.ActionLogin:
		credential, found = controller.vault.Find(target)
	default:
		return true
	}
	if !found {
		return controller.partition.config.Index == 0
	}
	return controller.partition.ownsCredential(credential)
}

type luaCommandProcessor struct {
	controller *botController
	maximumAge time.Duration
}

func (processor luaCommandProcessor) Process(ctx context.Context, command controlqueue.Command) error {
	maximumAge := processor.maximumAge
	if command.Action == controlqueue.ActionTeamDismiss {
		maximumAge = luaImmediateCommandMaximumAge
	}
	if err := validateLuaCommand(command, time.Now(), maximumAge); err != nil {
		fmt.Fprintf(os.Stderr, "BOT_COMMAND_REJECT request=%s action=%s target=%s admin_account=%s admin_role=%s server_id=%d error=%q\n",
			command.RequestID, command.Action, command.Target, command.AdminAccount, command.AdminRole, command.ServerID, clean(err))
		return nil
	}
	if !processor.controller.ownsCommandTarget(command.Action, command.Target) {
		fmt.Printf("BOT_COMMAND_SHARD_SKIP request=%s action=%s target=%s shard=%d/%d\n",
			command.RequestID, command.Action, command.Target,
			processor.controller.partition.config.Index, processor.controller.partition.config.Count)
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
	case controlqueue.ActionLoginTeams:
		if command.Target == controlqueue.LoginBatchAll {
			_, err = processor.controller.StartAll(ctx)
			break
		}
		teams, parseErr := strconv.Atoi(command.Target)
		if parseErr != nil {
			err = adminapi.ErrConflict
			break
		}
		_, err = processor.controller.StartTeams(ctx, teams)
	case controlqueue.ActionLoginLeaderTeams:
		_, err = processor.controller.StartLeaderTeams(ctx)
	case controlqueue.ActionLoginLeaderTeam:
		_, err = processor.controller.StartLeaderTeam(ctx, command.Target)
	case controlqueue.ActionLoginMore:
		count, parseErr := strconv.Atoi(command.Target)
		if parseErr != nil {
			err = adminapi.ErrConflict
			break
		}
		_, err = processor.controller.StartMore(ctx, count)
	case controlqueue.ActionKinStatus:
		err = processor.controller.WriteKinStatus(ctx)
	case controlqueue.ActionKinInviteRole:
		err = processor.controller.InviteRoleToKin(ctx, command.Target, command.AdminRole)
	case controlqueue.ActionRallyStart:
		err = processor.controller.SetRally(ctx, command.Target, true)
	case controlqueue.ActionRallyStop:
		err = processor.controller.SetRally(ctx, command.Target, false)
	case controlqueue.ActionWorldBossTest:
		err = processor.controller.StartWorldBossTest(ctx, command.Target)
	case controlqueue.ActionTeamDismiss:
		err = processor.controller.DismissTeam(ctx, command.Target)
		if errors.Is(err, adminapi.ErrNotFound) && processor.controller.partition.config.Count > 1 {
			return nil
		}
	case controlqueue.ActionBuyMantle:
		start, startErr := botbehavior.ProcessMantleFleet().Start(botbehavior.MantleFleetCommand{
			RequestID: command.RequestID, RunID: command.RunID, LadderEpoch: command.LadderEpoch,
			SourceGS: command.ServerID, IssuedAt: time.Unix(command.IssuedAtUnix, 0),
		}, time.Now())
		if startErr != nil {
			err = fmt.Errorf("%w: %v", adminapi.ErrConflict, startErr)
			break
		}
		fmt.Printf("BOT_MANTLE_FLEET_ACCEPT request=%s run=%s epoch=%d source_gs=%d online=%d started=%t joined=%t shard=%d/%d\n",
			command.RequestID, command.RunID, command.LadderEpoch, command.ServerID,
			start.Online, start.Started, start.Joined,
			processor.controller.partition.config.Index, processor.controller.partition.config.Count)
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

func validateLuaCommand(command controlqueue.Command, now time.Time, maximumAge time.Duration) error {
	if _, allowed := luaAdminRoles[command.AdminRole]; !allowed {
		return errors.New("admin role is not allowed")
	}
	if maximumAge <= 0 {
		maximumAge = 30 * time.Minute
	}
	issuedAt := time.Unix(command.IssuedAtUnix, 0)
	if issuedAt.Before(now.Add(-maximumAge)) || issuedAt.After(now.Add(luaCommandFutureSkew)) {
		return errors.New("command timestamp is outside the allowed window")
	}
	return nil
}
