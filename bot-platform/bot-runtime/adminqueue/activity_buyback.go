package adminqueue

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	OpActivityBuybackDay Operation = "ACTIVITY_BUYBACK_DAY"

	ActivityBuybackPolicyVersion     = "P8_BUYBACK_V1"
	ActivityBuybackHookVersion       = "P8_BUYBACK_HOOK_V1"
	ActivityBuybackSourceFingerprint = "bc2dda4ee16f5f5c2c17cce3aba874d5278a591d1694d0405d0b47fe9515aab8"

	ActivityTongKim      = "TONG_KIM"
	ActivityBachHoDuong  = "BACH_HO_DUONG"
	ActivityTieuDaoCoc   = "TIEU_DAO_COC"
	activityCoverageStem = "bot_activity_coverage_"
	activityEventStem    = "bot_activity_events_"
	activityEffectStem   = "bot_activity_buyback_"

	activityLedgerRefresh     = time.Minute
	activityCoverageMaxGap    = 10 * time.Minute
	activityCoverageEdgeSlack = 10 * time.Minute
	activityHistoryLimit      = 31 * 24 * time.Hour
	activityEffectApplied     = 70
	ActivityBuybackEffectDone = 100
)

var activityOrder = map[string]int{
	ActivityTongKim: 0, ActivityBachHoDuong: 1, ActivityTieuDaoCoc: 2,
}

func init() {
	allowedOperations[OpActivityBuybackDay] = struct{}{}
}

// ActivityBuybackCandidate is derived from the GameServer-owned event ledger.
// Price and rewards intentionally never cross the bot bridge.
type ActivityBuybackCandidate struct {
	Activity          string `json:"activity"`
	TargetDay         string `json:"target_day"`
	PolicyVersion     string `json:"policy_version"`
	SourceFingerprint string `json:"source_fingerprint"`
	RequestID         string `json:"request_id"`
	EffectPhase       int    `json:"effect_phase,omitempty"`
	InFlight          bool   `json:"in_flight,omitempty"`
}

func (candidate ActivityBuybackCandidate) Valid() bool {
	_, activityKnown := activityOrder[candidate.Activity]
	return activityKnown && validActivityDay(candidate.TargetDay) &&
		candidate.PolicyVersion == ActivityBuybackPolicyVersion &&
		strings.EqualFold(candidate.SourceFingerprint, ActivityBuybackSourceFingerprint)
}

func (candidate ActivityBuybackCandidate) DeterministicRequestID(role string) string {
	if !candidate.Valid() || validateRole(role) != nil {
		return ""
	}
	semantic := strings.ToLower(strings.TrimSpace(role)) + "\x00" + candidate.Activity + "\x00" +
		candidate.TargetDay + "\x00" + candidate.PolicyVersion
	digest := sha256.Sum256([]byte(semantic))
	return "buyback-" + hex.EncodeToString(digest[:])
}

type activityCounts struct {
	enter  int
	reward int
}

type activityEffectSnapshot struct {
	candidate ActivityBuybackCandidate
	roleKey   string
	updatedAt int64
}

type activityLedgerSnapshot struct {
	loadedAt time.Time
	days     []string
	covered  map[string]bool
	events   map[string]map[string]map[string]activityCounts
	reason   string
}

type activityRoleEffects struct {
	loadedAt          time.Time
	applied           map[string]struct{}
	byRequest         map[string]ActivityBuybackCandidate
	incomplete        activityEffectSnapshot
	hasIncomplete     bool
	receiptPending    activityEffectSnapshot
	hasReceiptPending bool
}

// ActivityBuybackEffectPhase reads the GS-owned durable effect ledger for one
// deterministic request. It is a reconciliation signal only; callers must not
// infer completion from any phase below ActivityBuybackEffectDone.
func (q *Queue) ActivityBuybackEffectPhase(role, requestID string, now time.Time) (int, bool) {
	role = strings.TrimSpace(role)
	if q == nil || validateRole(role) != nil || !validRequestID(requestID) || now.IsZero() {
		return 0, false
	}
	cache := activityCacheFor(q)
	roleKey := strings.ToLower(role)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.roleEffects == nil {
		cache.roleEffects = make(map[string]activityRoleEffects)
	}
	effects := cache.roleEffects[roleKey]
	if effects.loadedAt.IsZero() || now.Before(effects.loadedAt) ||
		now.Sub(effects.loadedAt) >= activityLedgerRefresh {
		effects = loadActivityRoleEffects(q.directory, role, now)
		cache.roleEffects[roleKey] = effects
	}
	candidate, found := effects.byRequest[requestID]
	return candidate.EffectPhase, found
}

type activityQueueCache struct {
	mu             sync.Mutex
	snapshot       activityLedgerSnapshot
	roleEffects    map[string]activityRoleEffects
	pendingLoaded  bool
	pendingRequest map[string]struct{}
}

var activityQueueCaches sync.Map // map[*Queue]*activityQueueCache

func activityCacheFor(queue *Queue) *activityQueueCache {
	if queue == nil {
		return nil
	}
	value, _ := activityQueueCaches.LoadOrStore(queue, &activityQueueCache{})
	return value.(*activityQueueCache)
}

// NextActivityBuyback returns one deterministic oldest-day candidate. All bot
// sessions share the cached snapshot, so 300 roles do not each scan the same
// historical files.
func (q *Queue) NextActivityBuyback(role string, now time.Time) (ActivityBuybackCandidate, bool, string) {
	role = strings.TrimSpace(role)
	if q == nil || validateRole(role) != nil || now.IsZero() {
		return ActivityBuybackCandidate{}, false, "invalid_candidate_query"
	}
	cache := activityCacheFor(q)
	cache.mu.Lock()
	if cache.snapshot.loadedAt.IsZero() || now.Before(cache.snapshot.loadedAt) ||
		now.Sub(cache.snapshot.loadedAt) >= activityLedgerRefresh {
		cache.snapshot = loadActivityLedgerSnapshot(q.directory, now)
	}
	snapshot := cache.snapshot
	if cache.roleEffects == nil {
		cache.roleEffects = make(map[string]activityRoleEffects)
	}
	roleKey := strings.ToLower(role)
	effects := cache.roleEffects[roleKey]
	if effects.loadedAt.IsZero() || now.Before(effects.loadedAt) ||
		now.Sub(effects.loadedAt) >= activityLedgerRefresh {
		effects = loadActivityRoleEffects(q.directory, role, now)
		cache.roleEffects[roleKey] = effects
	}
	cache.mu.Unlock()

	if effects.hasIncomplete {
		candidate := effects.incomplete.candidate
		if status, _, found := q.OperationStatus(candidate.RequestID); found {
			// A terminal receipt before the resumable effect reached DONE is a
			// ledger contradiction. Do not let a newer completed row hide it and
			// do not admit another mutation for this role.
			return ActivityBuybackCandidate{}, false,
				"activity_effect_terminal_before_done:" + strings.ToLower(status)
		}
		return candidate, true, "operation_in_flight"
	}
	if effects.hasReceiptPending {
		candidate := effects.receiptPending.candidate
		if _, _, found := q.OperationStatus(candidate.RequestID); !found {
			return candidate, true, "operation_receipt_pending"
		}
	}

	today := now.Format("20060102")
	for _, day := range snapshot.days {
		if day >= today || !snapshot.covered[day] {
			continue
		}
		for _, activity := range []string{ActivityTongKim, ActivityBachHoDuong, ActivityTieuDaoCoc} {
			semantic := activitySemanticKey(roleKey, activity, day)
			if _, done := effects.applied[semantic]; done {
				continue
			}
			counts := activityCounts{}
			if roles := snapshot.events[day]; roles != nil {
				if activities := roles[roleKey]; activities != nil {
					counts = activities[activity]
				}
			}
			if counts.enter != 0 || counts.reward != 0 {
				continue
			}
			candidate := ActivityBuybackCandidate{
				Activity: activity, TargetDay: day,
				PolicyVersion:     ActivityBuybackPolicyVersion,
				SourceFingerprint: ActivityBuybackSourceFingerprint,
			}
			candidate.RequestID = candidate.DeterministicRequestID(role)
			return candidate, true, "oldest_covered_inactive_day"
		}
	}
	if snapshot.reason != "" {
		return ActivityBuybackCandidate{}, false, snapshot.reason
	}
	return ActivityBuybackCandidate{}, false, "no_covered_inactive_day"
}

func activitySemanticKey(role, activity, day string) string {
	return strings.ToLower(strings.TrimSpace(role)) + "|" + activity + "|" + day + "|" +
		ActivityBuybackPolicyVersion
}

func (q *Queue) RequestActivityBuybackDay(role string, candidate ActivityBuybackCandidate,
	now time.Time) (string, error) {
	return q.requestActivityBuybackDay("", role, candidate, now)
}

func (q *Queue) RequestActivityBuybackDayWithID(requestID, role string,
	candidate ActivityBuybackCandidate, now time.Time) (string, error) {
	return q.requestActivityBuybackDay(requestID, role, candidate, now)
}

func (q *Queue) requestActivityBuybackDay(requestID, role string,
	candidate ActivityBuybackCandidate, now time.Time) (string, error) {
	role = strings.TrimSpace(role)
	if q == nil || validateRole(role) != nil || now.IsZero() || !candidate.Valid() {
		return "", fmt.Errorf("invalid activity buyback request")
	}
	expectedID := candidate.DeterministicRequestID(role)
	if requestID == "" {
		requestID = expectedID
	}
	if requestID != expectedID || !validRequestID(requestID) {
		return "", fmt.Errorf("activity buyback request id does not match semantic key")
	}
	if _, found := q.Receipt(requestID); found {
		return requestID, nil
	}

	cache := activityCacheFor(q)
	cache.mu.Lock()
	if !cache.pendingLoaded {
		cache.pendingRequest = loadPendingBuybackRequests(filepath.Join(q.directory, RequestFileName))
		cache.pendingLoaded = true
	}
	_, pending := cache.pendingRequest[requestID]
	cache.mu.Unlock()
	if pending {
		return requestID, nil
	}

	q.mu.Lock()
	q.sequence++
	var builder strings.Builder
	fmt.Fprintf(&builder, "v2\t%s\t%s\t%s\t%s", requestID, role, OpActivityBuybackDay, q.bootID)
	for _, value := range []string{candidate.Activity, candidate.TargetDay,
		candidate.PolicyVersion, candidate.SourceFingerprint, "0"} {
		builder.WriteByte('\t')
		builder.WriteString(value)
	}
	fmt.Fprintf(&builder, "\t%d\n", now.Unix())
	err := q.appendLocked(builder.String())
	q.mu.Unlock()
	if err != nil {
		return "", err
	}
	cache.mu.Lock()
	cache.pendingRequest[requestID] = struct{}{}
	cache.mu.Unlock()
	return requestID, nil
}

func loadPendingBuybackRequests(path string) map[string]struct{} {
	result := make(map[string]struct{})
	file, err := os.Open(path)
	if err != nil {
		return result
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 256*1024)
	for scanner.Scan() {
		fields := strings.Split(strings.TrimSuffix(scanner.Text(), "\r"), "\t")
		if len(fields) >= 4 && fields[3] == string(OpActivityBuybackDay) && validRequestID(fields[1]) {
			result[fields[1]] = struct{}{}
		}
	}
	return result
}

func loadActivityLedgerSnapshot(directory string, now time.Time) activityLedgerSnapshot {
	snapshot := activityLedgerSnapshot{
		loadedAt: now, covered: make(map[string]bool),
		events: make(map[string]map[string]map[string]activityCounts),
	}
	coveragePaths, _ := filepath.Glob(filepath.Join(directory, activityCoverageStem+"*.tsv"))
	for _, path := range coveragePaths {
		day := ledgerDayFromPath(path, activityCoverageStem)
		if !dayWithinHistory(day, now) {
			continue
		}
		if validateActivityCoverage(path, day, now.Location()) {
			snapshot.covered[day] = true
			snapshot.days = append(snapshot.days, day)
		}
	}
	sort.Strings(snapshot.days)
	for _, day := range snapshot.days {
		path := filepath.Join(directory, activityEventStem+day+".tsv")
		roles, valid := loadActivityEvents(path, day)
		if !valid {
			delete(snapshot.covered, day)
			continue
		}
		snapshot.events[day] = roles
	}
	if len(snapshot.days) == 0 {
		snapshot.reason = "activity_coverage_unavailable"
	}
	return snapshot
}

func ledgerDayFromPath(path, stem string) string {
	base := filepath.Base(path)
	if !strings.HasPrefix(base, stem) || !strings.HasSuffix(base, ".tsv") {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(base, stem), ".tsv")
}

func validActivityDay(day string) bool {
	if len(day) != 8 {
		return false
	}
	_, err := time.Parse("20060102", day)
	return err == nil
}

func dayWithinHistory(day string, now time.Time) bool {
	if !validActivityDay(day) {
		return false
	}
	parsed, err := time.ParseInLocation("20060102", day, now.Location())
	if err != nil || !parsed.Before(now) {
		return false
	}
	age := now.Sub(parsed)
	return age >= 0 && age <= activityHistoryLimit+24*time.Hour
}

func validateActivityCoverage(path, day string, location *time.Location) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var heartbeats []int64
	finalized := false
	valid := true
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 256*1024)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		fields := strings.Split(line, "\t")
		if len(fields) > 0 && fields[0] == "Kind" {
			continue
		}
		if len(fields) != 5 || fields[1] != day || fields[2] != ActivityBuybackHookVersion ||
			!strings.EqualFold(fields[3], ActivityBuybackSourceFingerprint) {
			valid = false
			continue
		}
		unixTime, parseErr := strconv.ParseInt(fields[4], 10, 64)
		if parseErr != nil || unixTime <= 0 {
			valid = false
			continue
		}
		switch fields[0] {
		case "HEARTBEAT":
			heartbeats = append(heartbeats, unixTime)
		case "FINALIZED":
			finalized = true
		default:
			valid = false
		}
	}
	if scanner.Err() != nil || !valid || !finalized || len(heartbeats) < 2 {
		return false
	}
	sort.Slice(heartbeats, func(i, j int) bool { return heartbeats[i] < heartbeats[j] })
	unique := heartbeats[:0]
	for _, stamp := range heartbeats {
		if len(unique) == 0 || unique[len(unique)-1] != stamp {
			unique = append(unique, stamp)
		}
	}
	start, err := time.ParseInLocation("20060102", day, location)
	if err != nil {
		return false
	}
	end := start.Add(24 * time.Hour)
	if time.Unix(unique[0], 0).After(start.Add(activityCoverageEdgeSlack)) ||
		time.Unix(unique[len(unique)-1], 0).Before(end.Add(-activityCoverageEdgeSlack)) {
		return false
	}
	for index := 1; index < len(unique); index++ {
		if time.Duration(unique[index]-unique[index-1])*time.Second > activityCoverageMaxGap {
			return false
		}
	}
	return true
}

func loadActivityEvents(path, day string) (map[string]map[string]activityCounts, bool) {
	roles := make(map[string]map[string]activityCounts)
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return roles, true
		}
		return nil, false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 256*1024)
	for scanner.Scan() {
		fields := strings.Split(strings.TrimSuffix(scanner.Text(), "\r"), "\t")
		if len(fields) > 0 && fields[0] == "Kind" {
			continue
		}
		if len(fields) != 8 || fields[1] != day || fields[5] != ActivityBuybackHookVersion ||
			!strings.EqualFold(fields[6], ActivityBuybackSourceFingerprint) {
			return nil, false
		}
		if fields[0] != "REAL_ENTER" && fields[0] != "REAL_REWARD" {
			return nil, false
		}
		if _, known := activityOrder[fields[3]]; !known || strings.TrimSpace(fields[2]) == "" {
			return nil, false
		}
		count, countErr := strconv.Atoi(fields[4])
		if countErr != nil || count < 1 || count > 100 {
			return nil, false
		}
		if _, timeErr := strconv.ParseInt(fields[7], 10, 64); timeErr != nil {
			return nil, false
		}
		roleKey := strings.ToLower(strings.TrimSpace(fields[2]))
		if roles[roleKey] == nil {
			roles[roleKey] = make(map[string]activityCounts)
		}
		counts := roles[roleKey][fields[3]]
		if fields[0] == "REAL_ENTER" {
			counts.enter += count
		} else {
			counts.reward += count
		}
		roles[roleKey][fields[3]] = counts
	}
	return roles, scanner.Err() == nil
}

func loadActivityRoleEffects(directory, role string, now time.Time) activityRoleEffects {
	snapshot := activityRoleEffects{
		loadedAt:  now,
		applied:   make(map[string]struct{}),
		byRequest: make(map[string]ActivityBuybackCandidate),
	}
	role = strings.TrimSpace(role)
	if validateRole(role) != nil {
		return snapshot
	}
	path := filepath.Join(directory, activityEffectStem+hex.EncodeToString([]byte(role))+".tsv")
	file, err := os.Open(path)
	if err != nil {
		return snapshot
	}
	defer file.Close()
	latest := make(map[string]activityEffectSnapshot)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 8192), 512*1024)
	for scanner.Scan() {
		fields := strings.Split(strings.TrimSuffix(scanner.Text(), "\r"), "\t")
		if len(fields) > 0 && fields[0] == "RequestId" {
			continue
		}
		if len(fields) < 9 || !validRequestID(fields[0]) || validateRole(fields[1]) != nil {
			continue
		}
		candidate := ActivityBuybackCandidate{
			RequestID: fields[0], Activity: fields[2], TargetDay: fields[3],
			PolicyVersion: fields[4], SourceFingerprint: fields[5],
		}
		phase, phaseErr := strconv.Atoi(fields[7])
		if phaseErr != nil || !candidate.Valid() {
			continue
		}
		updatedAt, timeErr := strconv.ParseInt(fields[len(fields)-1], 10, 64)
		if timeErr != nil {
			continue
		}
		candidate.EffectPhase = phase
		roleKey := strings.ToLower(strings.TrimSpace(fields[1]))
		if roleKey != strings.ToLower(role) {
			continue
		}
		latest[fields[0]] = activityEffectSnapshot{
			candidate: candidate, roleKey: roleKey, updatedAt: updatedAt,
		}
	}
	for _, effect := range latest {
		snapshot.byRequest[effect.candidate.RequestID] = effect.candidate
		semantic := activitySemanticKey(effect.roleKey, effect.candidate.Activity, effect.candidate.TargetDay)
		if effect.candidate.EffectPhase >= activityEffectApplied {
			snapshot.applied[semantic] = struct{}{}
		}
		// A GS effect and its bot_operations receipt are separate durable writes.
		// Keep DONE effects visible until the receipt lands, but always prioritize
		// an older incomplete mutation so a newer completed row cannot mask it.
		effect.candidate.InFlight = true
		if effect.candidate.EffectPhase < 100 {
			if !snapshot.hasIncomplete || activityEffectBefore(effect, snapshot.incomplete) {
				snapshot.incomplete = effect
				snapshot.hasIncomplete = true
			}
			continue
		}
		if !snapshot.hasReceiptPending || activityEffectBefore(effect, snapshot.receiptPending) {
			snapshot.receiptPending = effect
			snapshot.hasReceiptPending = true
		}
	}
	return snapshot
}

func activityEffectBefore(left, right activityEffectSnapshot) bool {
	if left.candidate.TargetDay != right.candidate.TargetDay {
		return left.candidate.TargetDay < right.candidate.TargetDay
	}
	leftOrder, leftKnown := activityOrder[left.candidate.Activity]
	rightOrder, rightKnown := activityOrder[right.candidate.Activity]
	if leftKnown != rightKnown {
		return leftKnown
	}
	if leftOrder != rightOrder {
		return leftOrder < rightOrder
	}
	if left.updatedAt != right.updatedAt {
		return left.updatedAt < right.updatedAt
	}
	return left.candidate.RequestID < right.candidate.RequestID
}
