package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/grantqueue"
)

const shardBridgePath = "/internal/shard-bridge"

const (
	shardBridgeMutationCapacity = 64
	shardBridgeClientCacheMax   = 16384
	shardBridgeClientCacheTrim  = 1024
	shardBridgeMutationFence    = 6 * time.Minute
	shardBridgeMutationWorkers  = 2
	shardBridgeDailyRefresh     = 5 * time.Second
)

type shardBridgeRequest struct {
	Action          string                              `json:"action"`
	IdempotencyKey  string                              `json:"idempotency_key,omitempty"`
	Role            string                              `json:"role,omitempty"`
	NowUnixNano     int64                               `json:"now_unix_nano,omitempty"`
	Online          []shardBridgeOnline                 `json:"online,omitempty"`
	Offline         []shardBridgeOnline                 `json:"offline,omitempty"`
	Template        grantqueue.Template                 `json:"template,omitempty"`
	Mantle          grantqueue.MantleRequest            `json:"mantle,omitempty"`
	MantleRunID     string                              `json:"mantle_run_id,omitempty"`
	MantleEpoch     uint64                              `json:"mantle_epoch,omitempty"`
	Count           int                                 `json:"count,omitempty"`
	Target          uint64                              `json:"target,omitempty"`
	RecipeID        uint16                              `json:"recipe_id,omitempty"`
	TeamNumber      uint16                              `json:"team_number,omitempty"`
	ShopID          int                                 `json:"shop_id,omitempty"`
	GoodsID         int                                 `json:"goods_id,omitempty"`
	GoodsTargets    []adminqueue.CraftGoodsTarget       `json:"goods_targets,omitempty"`
	ItemIDs         []uint32                            `json:"item_ids,omitempty"`
	EquipmentID     uint32                              `json:"equipment_id,omitempty"`
	OldID           uint32                              `json:"old_id,omitempty"`
	NewID           uint32                              `json:"new_id,omitempty"`
	SourceID        uint32                              `json:"source_id,omitempty"`
	FromLevel       int                                 `json:"from_level,omitempty"`
	ToLevel         int                                 `json:"to_level,omitempty"`
	Bind            int                                 `json:"bind,omitempty"`
	Batches         int                                 `json:"batches,omitempty"`
	FromEnhance     uint8                               `json:"from_enhance,omitempty"`
	TargetEnhance   uint8                               `json:"target_enhance,omitempty"`
	ExpectedEnhance uint8                               `json:"expected_enhance,omitempty"`
	SkillID         int32                               `json:"skill_id,omitempty"`
	Level           uint8                               `json:"level,omitempty"`
	Faction         uint8                               `json:"faction,omitempty"`
	Route           uint8                               `json:"route,omitempty"`
	BuildVersion    string                              `json:"build_version,omitempty"`
	Generation      uint64                              `json:"generation,omitempty"`
	ExpectedPK      int32                               `json:"expected_pk,omitempty"`
	RallyMapID      int32                               `json:"rally_map_id,omitempty"`
	RallyX          int32                               `json:"rally_x,omitempty"`
	RallyY          int32                               `json:"rally_y,omitempty"`
	PeriodKey       string                              `json:"period_key,omitempty"`
	TokenLevel      uint8                               `json:"token_level,omitempty"`
	ReputeCamp      uint8                               `json:"repute_camp,omitempty"`
	ReputeClass     uint8                               `json:"repute_class,omitempty"`
	Buyback         adminqueue.ActivityBuybackCandidate `json:"buyback,omitempty"`
	Incident        adminqueue.DefenseIncident          `json:"incident,omitempty"`
	RequestID       string                              `json:"request_id,omitempty"`
}

type shardBridgeOnline struct {
	Role              string `json:"role"`
	NowUnixNano       int64  `json:"now_unix_nano"`
	RoleID            uint32 `json:"role_id,omitempty"`
	SessionGeneration uint64 `json:"session_generation,omitempty"`
	GSID              int    `json:"gs_id,omitempty"`
}

type shardBridgeResponse struct {
	RequestID     string                              `json:"request_id,omitempty"`
	PayloadSHA256 string                              `json:"payload_sha256,omitempty"`
	Status        string                              `json:"status,omitempty"`
	Detail        string                              `json:"detail,omitempty"`
	Found         bool                                `json:"found,omitempty"`
	Pending       bool                                `json:"pending,omitempty"`
	Granted       bool                                `json:"granted,omitempty"`
	Incident      adminqueue.DefenseIncident          `json:"incident,omitempty"`
	Buyback       adminqueue.ActivityBuybackCandidate `json:"buyback,omitempty"`
	Reason        string                              `json:"reason,omitempty"`
	Mantle        grantqueue.MantleReceipt            `json:"mantle,omitempty"`
	EffectPhase   int                                 `json:"effect_phase,omitempty"`
	Error         string                              `json:"error,omitempty"`
}

type shardBridgeBroker struct {
	grant *grantqueue.Queue
	admin *adminqueue.Queue

	usernameHash [sha256.Size]byte
	passwordHash [sha256.Size]byte
	mu           sync.Mutex
	presence     map[string]int64
	mutationSlot chan struct{}
	requestMu    sync.Mutex
	requests     map[string]shardBridgeResponse
	inflight     map[string]chan struct{}
	requestOrder []string
}

func newShardBridgeBroker(grant *grantqueue.Queue, admin *adminqueue.Queue,
	username, password string) *shardBridgeBroker {
	return &shardBridgeBroker{
		grant: grant, admin: admin,
		usernameHash: sha256.Sum256([]byte(username)),
		passwordHash: sha256.Sum256([]byte(password)),
		presence:     make(map[string]int64),
		mutationSlot: make(chan struct{}, shardBridgeMutationCapacity),
		requests:     make(map[string]shardBridgeResponse),
		inflight:     make(map[string]chan struct{}),
	}
}

func (broker *shardBridgeBroker) Wrap(next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(shardBridgePath, broker)
	mux.Handle("/", next)
	return mux
}

func (broker *shardBridgeBroker) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	username, password, ok := request.BasicAuth()
	usernameHash := sha256.Sum256([]byte(username))
	passwordHash := sha256.Sum256([]byte(password))
	if !ok || subtle.ConstantTimeCompare(usernameHash[:], broker.usernameHash[:]) != 1 ||
		subtle.ConstantTimeCompare(passwordHash[:], broker.passwordHash[:]) != 1 {
		http.Error(writer, "unauthorized", http.StatusUnauthorized)
		return
	}
	if request.Method != http.MethodPost {
		http.Error(writer, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	decoder := json.NewDecoder(io.LimitReader(request.Body, 256*1024))
	decoder.DisallowUnknownFields()
	var input shardBridgeRequest
	if err := decoder.Decode(&input); err != nil {
		http.Error(writer, "invalid request", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		http.Error(writer, "invalid request", http.StatusBadRequest)
		return
	}
	response := broker.process(input)
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(writer).Encode(response)
}

func (broker *shardBridgeBroker) process(input shardBridgeRequest) (response shardBridgeResponse) {
	mutation := shardBridgeMutation(input.Action)
	if mutation && strings.TrimSpace(input.IdempotencyKey) == "" {
		response.Error = "idempotency key is required"
		return response
	}
	if mutation {
		select {
		case broker.mutationSlot <- struct{}{}:
			defer func() { <-broker.mutationSlot }()
		default:
			response.Error = "shard bridge mutation queue is full"
			return response
		}
		broker.requestMu.Lock()
		if cached, exists := broker.requests[input.IdempotencyKey]; exists {
			broker.requestMu.Unlock()
			return cached
		}
		if done := broker.inflight[input.IdempotencyKey]; done != nil {
			broker.requestMu.Unlock()
			<-done
			broker.requestMu.Lock()
			response = broker.requests[input.IdempotencyKey]
			broker.requestMu.Unlock()
			return response
		}
		done := make(chan struct{})
		broker.inflight[input.IdempotencyKey] = done
		broker.requestMu.Unlock()
		defer broker.finishMutation(input.IdempotencyKey, done, &response)
	}
	now := time.Unix(0, input.NowUnixNano)
	if input.NowUnixNano == 0 {
		now = time.Now()
	}
	var requestID string
	var err error
	switch input.Action {
	case "presence_sync":
		broker.applyOnline(input.Online)
		broker.applyOfflineBatch(input.Offline)
		return response
	case "presence_offline":
		broker.applyOffline(input.Role, input.NowUnixNano)
		return response
	case "grant_item":
		requestID, err = broker.grant.RequestItemWithID(input.IdempotencyKey, input.Role, input.Template, input.Count, now)
	case "grant_mantle":
		requestID, response.PayloadSHA256, err = broker.grant.RequestMantleWithID(
			input.IdempotencyKey, input.Mantle, now)
	case "grant_cash":
		requestID, err = broker.grant.RequestCashWithID(input.IdempotencyKey, input.Role, input.Target, now)
	case "admin_lifeskill":
		requestID, err = broker.admin.RequestLifeSkillRecipeWithID(input.IdempotencyKey, input.Role, input.RecipeID, now)
	case "admin_daily":
		requestID, err = broker.admin.RequestPartyDailyResourceWithID(input.IdempotencyKey, input.Role, input.TeamNumber, now)
	case "admin_craft_cash":
		requestID, err = broker.admin.RequestCraftGoodsCashWithID(input.IdempotencyKey, input.Role, input.ShopID, input.GoodsID, input.Count, now)
	case "admin_craft_targets":
		requestID, err = broker.admin.RequestCraftGoodsTargetBatchWithID(
			input.IdempotencyKey, input.Role, input.GoodsTargets, now)
	case "admin_recycle":
		requestID, err = broker.admin.RequestRecycleCraftItemsWithID(input.IdempotencyKey, input.Role, input.ItemIDs, now)
	case "admin_kimte":
		requestID, err = broker.admin.RequestKimTeWithID(input.IdempotencyKey, input.Role, input.EquipmentID, now)
	case "admin_forge_station_probe":
		requestID, err = broker.admin.RequestForgeStationProbeWithID(input.IdempotencyKey, input.Role, now)
	case "admin_exchange":
		requestID, err = broker.admin.RequestCrystalExchangeWithID(input.IdempotencyKey, input.Role, input.FromLevel, input.ToLevel, input.Bind, input.Batches, now)
	case "admin_exchange_from":
		requestID, err = broker.admin.RequestCrystalExchangeFromWithID(input.IdempotencyKey, input.Role, input.FromLevel, input.ToLevel,
			input.Bind, input.Batches, input.SourceID, now)
	case "admin_enhance":
		requestID, err = broker.admin.RequestEnhanceEquipmentDirectWithID(input.IdempotencyKey, input.Role, input.EquipmentID,
			input.FromEnhance, input.TargetEnhance, input.ItemIDs, now)
	case "admin_transfer":
		requestID, err = broker.admin.RequestEnhanceTransferDirectWithID(input.IdempotencyKey, input.Role, input.OldID, input.NewID,
			input.ExpectedEnhance, now)
	case "admin_reset_skill":
		requestID, err = broker.admin.RequestResetSkillPointWithID(input.IdempotencyKey, input.Role, input.Level, input.Faction,
			input.Route, input.BuildVersion, input.Generation, now)
	case "admin_book_purchase":
		requestID, err = broker.admin.RequestSkillBookPurchaseWithID(input.IdempotencyKey, input.Role, input.Faction, input.Route, input.Level, now)
	case "admin_book_train":
		requestID, err = broker.admin.RequestSkillBookTrainWithID(input.IdempotencyKey, input.Role, now)
	case "admin_aura_ensure":
		requestID, err = broker.admin.RequestAuraEnsureWithID(
			input.IdempotencyKey, input.Role, input.SkillID, now)
	case "admin_reset_pk":
		requestID, err = broker.admin.RequestResetPKValueWithID(input.IdempotencyKey, input.Role,
			input.ExpectedPK, input.Generation, now)
	case "admin_du_long_repute":
		requestID, err = broker.admin.RequestDuLongReputeConvertWithID(input.IdempotencyKey,
			input.Role, input.PeriodKey, input.TokenLevel, input.ReputeCamp, input.ReputeClass,
			input.Generation, now)
	case "admin_rally_teleport":
		requestID, err = broker.admin.RequestRallyTeleportWithID(input.IdempotencyKey,
			input.Role, input.RallyMapID, input.RallyX, input.RallyY, now)
	case "admin_rally_revive":
		requestID, err = broker.admin.RequestRallyRevive(input.Role, input.RallyMapID, now)
	case "admin_mantle_ladder":
		requestID, err = broker.admin.RequestMantleLadderRefresh(input.Role,
			input.MantleRunID, input.MantleEpoch, now)
	case "activity_buyback_next":
		response.Buyback, response.Found, response.Reason =
			broker.admin.NextActivityBuyback(input.Role, now)
		return response
	case "activity_buyback_request":
		requestID, err = broker.admin.RequestActivityBuybackDayWithID(
			input.IdempotencyKey, input.Role, input.Buyback, now)
	case "activity_buyback_effect":
		response.EffectPhase, response.Found = broker.admin.ActivityBuybackEffectPhase(
			input.Role, input.RequestID, now)
		return response
	case "defense_publish":
		requestID, err = broker.admin.PublishDefenseIncidentWithID(input.IdempotencyKey, input.Incident, now)
	case "defense_active":
		response.Incident, response.Found = broker.admin.ActiveDefenseIncident(now)
		return response
	case "admin_status":
		response.Status, response.Detail, response.Found = broker.admin.OperationStatus(input.RequestID)
		return response
	case "admin_pending":
		response.Pending, response.Found = broker.admin.OperationPending(input.RequestID)
		return response
	case "admin_daily_granted":
		response.Granted = broker.admin.DailyResourceGranted(input.TeamNumber, input.Role, now)
		return response
	case "mantle_receipt":
		response.Mantle, response.Found, err = broker.grant.MantleReceipt(input.RequestID)
		if err != nil {
			response.Error = err.Error()
		}
		return response
	default:
		err = errors.New("unsupported shard bridge action")
	}
	if err != nil {
		response.Error = err.Error()
		return response
	}
	response.RequestID = requestID
	return response
}

func (broker *shardBridgeBroker) finishMutation(requestID string, done chan struct{}, response *shardBridgeResponse) {
	broker.requestMu.Lock()
	if response != nil {
		broker.requests[requestID] = *response
		broker.requestOrder = append(broker.requestOrder, requestID)
		if len(broker.requestOrder) > 16384 {
			drop := len(broker.requestOrder) - 15360
			for _, expiredID := range broker.requestOrder[:drop] {
				delete(broker.requests, expiredID)
			}
			broker.requestOrder = append([]string(nil), broker.requestOrder[drop:]...)
		}
	}
	delete(broker.inflight, requestID)
	close(done)
	broker.requestMu.Unlock()
}

func shardBridgeMutation(action string) bool {
	switch action {
	case "grant_item", "grant_mantle", "grant_cash", "admin_lifeskill", "admin_daily", "admin_craft_cash",
		"admin_craft_targets",
		"admin_recycle", "admin_kimte", "admin_forge_station_probe", "admin_exchange", "admin_exchange_from", "admin_enhance",
		"admin_transfer", "admin_reset_skill", "admin_book_purchase", "admin_book_train",
		"admin_aura_ensure", "admin_reset_pk", "activity_buyback_request", "defense_publish",
		"admin_rally_teleport", "admin_rally_revive":
		return true
	default:
		return false
	}
}

func (broker *shardBridgeBroker) applyOnline(entries []shardBridgeOnline) {
	broker.mu.Lock()
	defer broker.mu.Unlock()
	for _, entry := range entries {
		role := strings.TrimSpace(entry.Role)
		if role == "" || entry.NowUnixNano <= broker.presence[strings.ToLower(role)] {
			continue
		}
		broker.presence[strings.ToLower(role)] = entry.NowUnixNano
		now := time.Unix(0, entry.NowUnixNano)
		broker.grant.MarkOnlineSession(role, entry.RoleID, entry.SessionGeneration, entry.GSID, now)
		broker.admin.MarkOnline(role, now)
	}
}

func (broker *shardBridgeBroker) applyOffline(role string, timestamp int64) {
	broker.applyOfflineBatch([]shardBridgeOnline{{Role: role, NowUnixNano: timestamp}})
}

func (broker *shardBridgeBroker) applyOfflineBatch(entries []shardBridgeOnline) {
	roles := make([]string, 0, len(entries))
	latest := int64(0)
	broker.mu.Lock()
	defer broker.mu.Unlock()
	for _, entry := range entries {
		role := strings.TrimSpace(entry.Role)
		if role == "" {
			continue
		}
		timestamp := entry.NowUnixNano
		if timestamp == 0 {
			timestamp = time.Now().UnixNano()
		}
		key := strings.ToLower(role)
		if timestamp <= broker.presence[key] {
			continue
		}
		broker.presence[key] = timestamp
		roles = append(roles, role)
		if timestamp > latest {
			latest = timestamp
		}
	}
	if len(roles) == 0 {
		return
	}
	now := time.Unix(0, latest)
	broker.grant.MarkOfflineBatch(roles, now)
	broker.admin.MarkOfflineBatch(roles, now)
}

type shardBridgeClient struct {
	address  string
	username string
	password string
	client   http.Client

	mu           sync.Mutex
	online       map[string]shardBridgeOnline
	offline      map[string]shardBridgeOnline
	statuses     map[string]shardBridgeLocalStatus
	readCache    map[string]shardBridgeReadCache
	readPending  map[string]struct{}
	statusOrder  []string
	readOrder    []string
	mutationKeys map[string]string

	mutationPrefix   string
	mutationSequence atomic.Uint64
	mutationQueue    chan shardBridgePending
	mutationRetry    chan struct{}
	readQueue        chan shardBridgeReadRequest
	readSlots        chan struct{}
}

type shardBridgePending struct {
	requestID string
	input     shardBridgeRequest
	backoff   time.Duration
}

type shardBridgeLocalStatus struct {
	forwarded       bool
	status          string
	detail          string
	signature       string
	remoteRequestID string
	expiresAt       time.Time
	updatedAt       time.Time
}

type shardBridgeReadRequest struct {
	key   string
	input shardBridgeRequest
}

type shardBridgeReadCache struct {
	response  shardBridgeResponse
	valid     bool
	refreshAt time.Time
	updatedAt time.Time
}

func newShardBridgeClient(basePort int, username, password string) *shardBridgeClient {
	address := fmt.Sprintf("http://127.0.0.1:%d%s", basePort, shardBridgePath)
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		digest := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", address, time.Now().UnixNano())))
		copy(random[:], digest[:])
	}
	return &shardBridgeClient{
		address:  address,
		username: username, password: password,
		client:         http.Client{},
		online:         make(map[string]shardBridgeOnline),
		offline:        make(map[string]shardBridgeOnline),
		statuses:       make(map[string]shardBridgeLocalStatus),
		readCache:      make(map[string]shardBridgeReadCache),
		readPending:    make(map[string]struct{}),
		mutationKeys:   make(map[string]string),
		mutationPrefix: hex.EncodeToString(random[:]),
		mutationQueue:  make(chan shardBridgePending, 1024),
		mutationRetry:  make(chan struct{}, 1024),
		readQueue:      make(chan shardBridgeReadRequest, 1024),
		readSlots:      make(chan struct{}, 4),
	}
}

func (client *shardBridgeClient) Run(ctx context.Context) {
	for worker := 0; worker < shardBridgeMutationWorkers; worker++ {
		go client.runMutationRelay(ctx)
	}
	for worker := 0; worker < 2; worker++ {
		go client.runReadRelay(ctx)
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			client.flushOnline(ctx)
			client.cleanupStatuses(time.Now())
		}
	}
}

func (client *shardBridgeClient) MarkOnline(role string, now time.Time) {
	role = strings.TrimSpace(role)
	if role == "" {
		return
	}
	client.mu.Lock()
	key := strings.ToLower(role)
	entry := client.online[key]
	entry.Role = role
	entry.NowUnixNano = now.UnixNano()
	client.online[key] = entry
	delete(client.offline, key)
	client.mu.Unlock()
}

func (client *shardBridgeClient) MarkOnlineSession(role string, roleID uint32, generation uint64, gsID int, now time.Time) {
	role = strings.TrimSpace(role)
	if role == "" || gsID < 0 {
		return
	}
	client.mu.Lock()
	key := strings.ToLower(role)
	client.online[key] = shardBridgeOnline{
		Role: role, NowUnixNano: now.UnixNano(), RoleID: roleID,
		SessionGeneration: generation, GSID: gsID,
	}
	delete(client.offline, key)
	client.mu.Unlock()
}

func (client *shardBridgeClient) MarkOffline(role string, now time.Time) {
	role = strings.TrimSpace(role)
	if role == "" {
		return
	}
	client.mu.Lock()
	key := strings.ToLower(role)
	delete(client.online, key)
	client.offline[key] = shardBridgeOnline{Role: role, NowUnixNano: now.UnixNano()}
	client.mu.Unlock()
}

func (client *shardBridgeClient) flushOnline(ctx context.Context) {
	client.mu.Lock()
	entries := make([]shardBridgeOnline, 0, len(client.online))
	for _, entry := range client.online {
		entries = append(entries, entry)
	}
	offline := make([]shardBridgeOnline, 0, len(client.offline))
	for _, entry := range client.offline {
		offline = append(offline, entry)
	}
	client.mu.Unlock()
	if len(entries) == 0 && len(offline) == 0 {
		return
	}
	if _, err := client.call(ctx, shardBridgeRequest{Action: "presence_sync", Online: entries, Offline: offline}); err != nil {
		return
	}
	client.mu.Lock()
	for _, entry := range offline {
		key := strings.ToLower(entry.Role)
		if current, exists := client.offline[key]; exists && current.NowUnixNano == entry.NowUnixNano {
			delete(client.offline, key)
		}
	}
	client.mu.Unlock()
}

func (client *shardBridgeClient) call(ctx context.Context, input shardBridgeRequest) (shardBridgeResponse, error) {
	timeout := 750 * time.Millisecond
	switch input.Action {
	case "admin_status", "admin_pending", "admin_daily_granted", "defense_active", "activity_buyback_effect":
		timeout = 250 * time.Millisecond
		select {
		case client.readSlots <- struct{}{}:
			defer func() { <-client.readSlots }()
		default:
			return shardBridgeResponse{}, errors.New("shard bridge read admission is busy")
		}
	case "presence_sync", "presence_offline":
		timeout = 500 * time.Millisecond
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, err := json.Marshal(input)
	if err != nil {
		return shardBridgeResponse{}, err
	}
	request, err := http.NewRequestWithContext(callCtx, http.MethodPost, client.address, bytes.NewReader(body))
	if err != nil {
		return shardBridgeResponse{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.SetBasicAuth(client.username, client.password)
	response, err := client.client.Do(request)
	if err != nil {
		return shardBridgeResponse{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return shardBridgeResponse{}, fmt.Errorf("shard bridge returned HTTP %d", response.StatusCode)
	}
	var output shardBridgeResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&output); err != nil {
		return shardBridgeResponse{}, err
	}
	if output.Error != "" {
		return output, errors.New(output.Error)
	}
	return output, nil
}

func (client *shardBridgeClient) request(input shardBridgeRequest, now time.Time) (string, error) {
	return client.requestWithID(input, now, "")
}

func (client *shardBridgeClient) requestWithID(input shardBridgeRequest, now time.Time,
	explicitID string) (string, error) {
	if now.IsZero() {
		return "", errors.New("issued time is required")
	}
	input.ItemIDs = append([]uint32(nil), input.ItemIDs...)
	input.Online = append([]shardBridgeOnline(nil), input.Online...)
	input.Offline = append([]shardBridgeOnline(nil), input.Offline...)
	signature, err := shardBridgeMutationSignature(input)
	if err != nil {
		return "", err
	}
	current := time.Now()
	client.mu.Lock()
	if explicitID != "" {
		if existing, found := client.statuses[explicitID]; found && current.Before(existing.expiresAt) {
			if existing.signature != signature {
				client.mu.Unlock()
				return "", errors.New("shard bridge idempotency key signature mismatch")
			}
			client.mu.Unlock()
			return explicitID, nil
		}
	}
	if existingID := client.mutationKeys[signature]; existingID != "" {
		if existing, found := client.statuses[existingID]; found && current.Before(existing.expiresAt) {
			client.mu.Unlock()
			return existingID, nil
		}
		delete(client.mutationKeys, signature)
	}
	if !client.ensureStatusCapacityLocked(current) {
		client.mu.Unlock()
		return "", errors.New("shard bridge mutation status cache is full")
	}
	requestID := explicitID
	if requestID == "" {
		requestID = fmt.Sprintf("bridge-%s-%d", client.mutationPrefix, client.mutationSequence.Add(1))
	}
	input.NowUnixNano = now.UnixNano()
	input.IdempotencyKey = requestID
	pending := shardBridgePending{requestID: requestID, input: input}
	client.statuses[requestID] = shardBridgeLocalStatus{
		signature: signature, expiresAt: current.Add(shardBridgeMutationFence), updatedAt: current,
	}
	client.mutationKeys[signature] = requestID
	client.statusOrder = append(client.statusOrder, requestID)
	client.mu.Unlock()
	select {
	case client.mutationQueue <- pending:
		return requestID, nil
	default:
		client.mu.Lock()
		delete(client.statuses, requestID)
		if client.mutationKeys[signature] == requestID {
			delete(client.mutationKeys, signature)
		}
		client.compactStatusOrderLocked()
		client.mu.Unlock()
		return "", errors.New("shard bridge mutation queue is full")
	}
}

func shardBridgeMutationSignature(input shardBridgeRequest) (string, error) {
	input.IdempotencyKey = ""
	input.NowUnixNano = 0
	input.RequestID = ""
	input.Role = strings.ToLower(strings.TrimSpace(input.Role))
	input.ItemIDs = append([]uint32(nil), input.ItemIDs...)
	sort.Slice(input.ItemIDs, func(left, right int) bool { return input.ItemIDs[left] < input.ItemIDs[right] })
	payload, err := json.Marshal(input)
	if err != nil {
		return "", fmt.Errorf("encode shard bridge mutation signature: %w", err)
	}
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:]), nil
}

func (client *shardBridgeClient) runMutationRelay(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case pending := <-client.mutationQueue:
			client.forwardMutation(ctx, pending)
		}
	}
}

func (client *shardBridgeClient) runReadRelay(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case pending := <-client.readQueue:
			client.refreshRead(ctx, pending)
		}
	}
}

func (client *shardBridgeClient) refreshRead(ctx context.Context, pending shardBridgeReadRequest) {
	output, err := client.call(ctx, pending.input)
	now := time.Now()
	client.mu.Lock()
	defer client.mu.Unlock()
	delete(client.readPending, pending.key)
	entry, exists := client.readCache[pending.key]
	if !exists {
		client.readOrder = append(client.readOrder, pending.key)
	}
	entry.updatedAt = now
	if err != nil {
		entry.refreshAt = now.Add(500 * time.Millisecond)
		client.readCache[pending.key] = entry
		client.trimReadCacheLocked()
		return
	}
	entry.response = output
	entry.valid = true
	switch pending.input.Action {
	case "admin_status":
		if output.Found {
			client.releaseMutationFenceLocked(pending.input.RequestID)
			entry.refreshAt = now.Add(10 * time.Minute)
		} else {
			entry.refreshAt = now.Add(250 * time.Millisecond)
		}
	case "admin_pending":
		if output.Found && !output.Pending {
			client.releaseMutationFenceLocked(pending.input.RequestID)
			entry.refreshAt = now.Add(10 * time.Minute)
		} else {
			entry.refreshAt = now.Add(250 * time.Millisecond)
		}
	case "admin_daily_granted":
		if output.Granted {
			entry.refreshAt = now.Add(24 * time.Hour)
		} else {
			entry.refreshAt = now.Add(shardBridgeDailyRefresh)
		}
	case "activity_buyback_effect":
		if output.Found && output.EffectPhase >= adminqueue.ActivityBuybackEffectDone {
			entry.refreshAt = now.Add(10 * time.Minute)
		} else {
			entry.refreshAt = now.Add(time.Second)
		}
	case "mantle_receipt":
		if output.Found {
			client.releaseMutationFenceLocked(pending.input.RequestID)
			entry.refreshAt = now.Add(10 * time.Minute)
		} else {
			entry.refreshAt = now.Add(250 * time.Millisecond)
		}
	default:
		entry.refreshAt = now.Add(time.Second)
	}
	client.readCache[pending.key] = entry
	client.trimReadCacheLocked()
}

func (client *shardBridgeClient) cachedRead(key string, input shardBridgeRequest) (shardBridgeResponse, bool) {
	now := time.Now()
	client.mu.Lock()
	entry, exists := client.readCache[key]
	_, pending := client.readPending[key]
	enqueue := false
	if !pending && (!exists || !now.Before(entry.refreshAt)) {
		client.readPending[key] = struct{}{}
		enqueue = true
	}
	client.mu.Unlock()
	if enqueue {
		select {
		case client.readQueue <- shardBridgeReadRequest{key: key, input: input}:
		default:
			client.mu.Lock()
			delete(client.readPending, key)
			client.mu.Unlock()
		}
	}
	return entry.response, exists && entry.valid
}

func (client *shardBridgeClient) forwardMutation(ctx context.Context, pending shardBridgePending) {
	issuedAt := time.Unix(0, pending.input.NowUnixNano)
	if time.Since(issuedAt) > shardBridgeMutationFence {
		client.setDefinitiveRejection(pending.requestID, "bridge_unavailable_timeout")
		return
	}
	output, err := client.call(ctx, pending.input)
	if err == nil {
		if output.RequestID == "" {
			client.setDefinitiveRejection(pending.requestID, "bridge_request_id_missing")
			return
		}
		client.setForwardedStatus(pending.requestID, output.RequestID)
		return
	}
	if output.Error != "" && output.Error != "shard bridge mutation queue is full" {
		client.setDefinitiveRejection(pending.requestID, output.Error)
		return
	}
	if pending.backoff <= 0 {
		pending.backoff = time.Second
	} else if pending.backoff < 10*time.Second {
		pending.backoff *= 2
		if pending.backoff > 10*time.Second {
			pending.backoff = 10 * time.Second
		}
	}
	client.scheduleMutationRetry(ctx, pending)
}

// scheduleMutationRetry prevents one unavailable request from blocking every
// later mutation in the shard. A fixed semaphore bounds outstanding timers.
func (client *shardBridgeClient) scheduleMutationRetry(ctx context.Context, pending shardBridgePending) {
	select {
	case client.mutationRetry <- struct{}{}:
	default:
		client.setDefinitiveRejection(pending.requestID, "bridge_retry_capacity_full")
		return
	}
	time.AfterFunc(pending.backoff, func() {
		defer func() { <-client.mutationRetry }()
		select {
		case <-ctx.Done():
			return
		case client.mutationQueue <- pending:
			return
		default:
			client.setDefinitiveRejection(pending.requestID, "bridge_retry_queue_full")
		}
	})
}

func (client *shardBridgeClient) setForwardedStatus(localRequestID, remoteRequestID string) {
	client.mu.Lock()
	if existing, exists := client.statuses[localRequestID]; exists {
		existing.forwarded = true
		existing.status = ""
		existing.detail = ""
		existing.remoteRequestID = remoteRequestID
		existing.updatedAt = time.Now()
		client.statuses[localRequestID] = existing
	}
	client.mu.Unlock()
}

func (client *shardBridgeClient) setDefinitiveRejection(requestID, detail string) {
	client.mu.Lock()
	if existing, exists := client.statuses[requestID]; exists {
		existing.forwarded = false
		existing.status = "REJECTED"
		existing.detail = detail
		existing.updatedAt = time.Now()
		client.statuses[requestID] = existing
		client.releaseMutationFenceLocked(requestID)
	}
	client.mu.Unlock()
}

func (client *shardBridgeClient) releaseMutationFenceLocked(requestID string) {
	localRequestID := requestID
	status, exists := client.statuses[localRequestID]
	if !exists {
		for candidateID, candidate := range client.statuses {
			if candidate.remoteRequestID == requestID {
				localRequestID = candidateID
				status = candidate
				exists = true
				break
			}
		}
	}
	if !exists || status.signature == "" {
		return
	}
	if client.mutationKeys[status.signature] == localRequestID {
		delete(client.mutationKeys, status.signature)
	}
}

func (client *shardBridgeClient) ensureStatusCapacityLocked(now time.Time) bool {
	if len(client.statuses) < shardBridgeClientCacheMax {
		client.compactStatusOrderLocked()
		return true
	}
	kept := make([]string, 0, len(client.statusOrder))
	for _, requestID := range client.statusOrder {
		status, exists := client.statuses[requestID]
		if !exists {
			continue
		}
		activeFence := status.signature != "" && client.mutationKeys[status.signature] == requestID &&
			now.Before(status.expiresAt)
		if len(client.statuses) >= shardBridgeClientCacheMax && !activeFence {
			delete(client.statuses, requestID)
			continue
		}
		kept = append(kept, requestID)
	}
	client.statusOrder = kept
	return len(client.statuses) < shardBridgeClientCacheMax
}

func (client *shardBridgeClient) compactStatusOrderLocked() {
	if len(client.statusOrder) <= shardBridgeClientCacheMax+shardBridgeClientCacheTrim {
		return
	}
	kept := make([]string, 0, len(client.statuses))
	for _, requestID := range client.statusOrder {
		if _, exists := client.statuses[requestID]; exists {
			kept = append(kept, requestID)
		}
	}
	client.statusOrder = kept
}

func (client *shardBridgeClient) trimReadCacheLocked() {
	if len(client.readCache) <= shardBridgeClientCacheMax {
		client.compactReadOrderLocked()
		return
	}
	drop := len(client.readCache) - (shardBridgeClientCacheMax - shardBridgeClientCacheTrim)
	for drop > 0 && len(client.readOrder) > 0 {
		key := client.readOrder[0]
		client.readOrder = client.readOrder[1:]
		if _, exists := client.readCache[key]; !exists {
			continue
		}
		delete(client.readCache, key)
		drop--
	}
	client.readOrder = append([]string(nil), client.readOrder...)
}

func (client *shardBridgeClient) compactReadOrderLocked() {
	if len(client.readOrder) <= shardBridgeClientCacheMax+shardBridgeClientCacheTrim {
		return
	}
	kept := make([]string, 0, len(client.readCache))
	for _, key := range client.readOrder {
		if _, exists := client.readCache[key]; exists {
			kept = append(kept, key)
		}
	}
	client.readOrder = kept
}

func (client *shardBridgeClient) cleanupStatuses(now time.Time) {
	client.mu.Lock()
	for requestID, status := range client.statuses {
		if now.Sub(status.updatedAt) > 2*time.Hour {
			client.releaseMutationFenceLocked(requestID)
			delete(client.statuses, requestID)
		}
	}
	for key, entry := range client.readCache {
		if now.Sub(entry.updatedAt) > 2*time.Hour {
			delete(client.readCache, key)
			delete(client.readPending, key)
		}
	}
	for signature, requestID := range client.mutationKeys {
		status, exists := client.statuses[requestID]
		if !exists || !now.Before(status.expiresAt) {
			delete(client.mutationKeys, signature)
		}
	}
	client.compactStatusOrderLocked()
	client.trimReadCacheLocked()
	client.mu.Unlock()
}

func (client *shardBridgeClient) RequestItem(role string, template grantqueue.Template, count int, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "grant_item", Role: role, Template: template, Count: count}, now)
}

func (client *shardBridgeClient) RequestItemWithID(requestID, role string,
	template grantqueue.Template, count int, now time.Time) (string, error) {

	return client.requestWithID(shardBridgeRequest{
		Action: "grant_item", Role: role, Template: template, Count: count,
	}, now, requestID)
}

func (client *shardBridgeClient) RequestMantle(request grantqueue.MantleRequest, now time.Time) (string, string, error) {
	requestID, err := client.request(shardBridgeRequest{Action: "grant_mantle", Role: request.RoleName, Mantle: request}, now)
	if err != nil {
		return "", "", err
	}
	return requestID, grantqueue.MantlePayloadSHA256(requestID, request, now), nil
}
func (client *shardBridgeClient) MantleReceipt(requestID string) (grantqueue.MantleReceipt, bool, error) {
	if strings.TrimSpace(requestID) == "" {
		return grantqueue.MantleReceipt{}, false, errors.New("request id is required")
	}
	output, valid := client.cachedRead("mantle:"+requestID,
		shardBridgeRequest{Action: "mantle_receipt", RequestID: requestID})
	if !valid {
		return grantqueue.MantleReceipt{}, false, nil
	}
	return output.Mantle, output.Found, nil
}
func (client *shardBridgeClient) RequestCash(role string, target uint64, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "grant_cash", Role: role, Target: target}, now)
}
func (client *shardBridgeClient) RequestLifeSkillRecipe(role string, recipeID uint16, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_lifeskill", Role: role, RecipeID: recipeID}, now)
}
func (client *shardBridgeClient) RequestPartyDailyResource(role string, team uint16, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_daily", Role: role, TeamNumber: team}, now)
}
func (client *shardBridgeClient) RequestCraftGoodsCash(role string, shopID, goodsID, count int, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_craft_cash", Role: role, ShopID: shopID, GoodsID: goodsID, Count: count}, now)
}

func (client *shardBridgeClient) RequestCraftGoodsTargetBatch(role string,
	goods []adminqueue.CraftGoodsTarget, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{
		Action: "admin_craft_targets", Role: role,
		GoodsTargets: append([]adminqueue.CraftGoodsTarget(nil), goods...),
	}, now)
}
func (client *shardBridgeClient) RequestRecycleCraftItems(role string, itemIDs []uint32, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_recycle", Role: role, ItemIDs: itemIDs}, now)
}
func (client *shardBridgeClient) RequestKimTe(role string, equipmentID uint32, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_kimte", Role: role, EquipmentID: equipmentID}, now)
}
func (client *shardBridgeClient) RequestForgeStationProbe(role string, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_forge_station_probe", Role: role}, now)
}
func (client *shardBridgeClient) RequestCrystalExchange(role string, fromLevel, toLevel, bind, batches int, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_exchange", Role: role, FromLevel: fromLevel, ToLevel: toLevel, Bind: bind, Batches: batches}, now)
}
func (client *shardBridgeClient) RequestCrystalExchangeFrom(role string, fromLevel, toLevel, bind, batches int, sourceID uint32, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_exchange_from", Role: role, FromLevel: fromLevel, ToLevel: toLevel, Bind: bind, Batches: batches, SourceID: sourceID}, now)
}
func (client *shardBridgeClient) RequestEnhanceEquipmentDirect(role string, equipmentID uint32, fromEnhance, targetEnhance uint8, crystalIDs []uint32, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_enhance", Role: role, EquipmentID: equipmentID, FromEnhance: fromEnhance, TargetEnhance: targetEnhance, ItemIDs: crystalIDs}, now)
}
func (client *shardBridgeClient) RequestEnhanceTransferDirect(role string, oldID, newID uint32, expectedEnhance uint8, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_transfer", Role: role, OldID: oldID, NewID: newID, ExpectedEnhance: expectedEnhance}, now)
}
func (client *shardBridgeClient) RequestResetSkillPoint(role string, level, faction, route uint8, buildVersion string, generation uint64, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_reset_skill", Role: role, Level: level, Faction: faction, Route: route, BuildVersion: buildVersion, Generation: generation}, now)
}
func (client *shardBridgeClient) RequestSkillBookPurchase(role string, faction, route uint8, level byte, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_book_purchase", Role: role, Faction: faction, Route: route, Level: level}, now)
}
func (client *shardBridgeClient) RequestSkillBookTrain(role string, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_book_train", Role: role}, now)
}
func (client *shardBridgeClient) RequestAuraEnsure(role string, skillID int32, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_aura_ensure", Role: role, SkillID: skillID}, now)
}
func (client *shardBridgeClient) RequestResetPKValue(role string, expected int32, generation uint64, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "admin_reset_pk", Role: role, ExpectedPK: expected, Generation: generation}, now)
}
func (client *shardBridgeClient) RequestRallyTeleport(role string, mapID, x, y int32, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{
		Action: "admin_rally_teleport", Role: role,
		RallyMapID: mapID, RallyX: x, RallyY: y,
	}, now)
}
func (client *shardBridgeClient) RequestRallyRevive(role string, mapID int32, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{
		Action: "admin_rally_revive", Role: role, RallyMapID: mapID,
	}, now)
}
func (client *shardBridgeClient) RequestMantleLadderRefresh(role, runID string,
	epoch uint64, now time.Time) (string, error) {
	// runID cũng là khoá idempotency: chỉ một lượt được mở dù nhiều shard cùng xin.
	return client.requestWithID(shardBridgeRequest{
		Action: "admin_mantle_ladder", Role: role,
		MantleRunID: runID, MantleEpoch: epoch,
	}, now, runID)
}
func (client *shardBridgeClient) RequestDuLongReputeConvert(role, periodKey string,
	tokenLevel, camp, class uint8, generation uint64, now time.Time) (string, error) {

	requestID := adminqueue.DuLongReputeRequestID(role, periodKey, tokenLevel, camp, class)
	return client.requestWithID(shardBridgeRequest{
		Action: "admin_du_long_repute", Role: role, PeriodKey: periodKey,
		TokenLevel: tokenLevel, ReputeCamp: camp, ReputeClass: class, Generation: generation,
	}, now, requestID)
}
func (client *shardBridgeClient) NextActivityBuyback(role string, now time.Time) (adminqueue.ActivityBuybackCandidate, bool, string) {
	if now.IsZero() || strings.TrimSpace(role) == "" {
		return adminqueue.ActivityBuybackCandidate{}, false, "invalid_candidate_query"
	}
	key := "buyback:next:" + strings.ToLower(strings.TrimSpace(role))
	output, valid := client.cachedRead(key, shardBridgeRequest{
		Action: "activity_buyback_next", Role: role, NowUnixNano: now.UnixNano(),
	})
	if !valid {
		return adminqueue.ActivityBuybackCandidate{}, false, "candidate_snapshot_pending"
	}
	return output.Buyback, output.Found, output.Reason
}
func (client *shardBridgeClient) RequestActivityBuybackDay(role string,
	candidate adminqueue.ActivityBuybackCandidate, now time.Time) (string, error) {
	return client.requestWithID(shardBridgeRequest{
		Action: "activity_buyback_request", Role: role, Buyback: candidate,
	}, now, candidate.RequestID)
}
func (client *shardBridgeClient) ActivityBuybackEffectPhase(role, requestID string,
	now time.Time) (int, bool) {
	if now.IsZero() || strings.TrimSpace(role) == "" || strings.TrimSpace(requestID) == "" {
		return 0, false
	}
	key := "buyback:effect:" + strings.ToLower(strings.TrimSpace(role)) + ":" + requestID
	output, valid := client.cachedRead(key, shardBridgeRequest{
		Action: "activity_buyback_effect", Role: role, RequestID: requestID,
		NowUnixNano: now.UnixNano(),
	})
	return output.EffectPhase, valid && output.Found
}
func (client *shardBridgeClient) PublishDefenseIncident(incident adminqueue.DefenseIncident, now time.Time) (string, error) {
	return client.request(shardBridgeRequest{Action: "defense_publish", Incident: incident}, now)
}
func (client *shardBridgeClient) ActiveDefenseIncident(now time.Time) (adminqueue.DefenseIncident, bool) {
	if now.IsZero() {
		return adminqueue.DefenseIncident{}, false
	}
	output, valid := client.cachedRead("defense:active", shardBridgeRequest{
		Action: "defense_active", NowUnixNano: now.UnixNano(),
	})
	return output.Incident, valid && output.Found && output.Incident.Active(now)
}
func (client *shardBridgeClient) OperationStatus(requestID string) (string, string, bool) {
	client.mu.Lock()
	local, localRequest := client.statuses[requestID]
	client.mu.Unlock()
	remoteRequestID := requestID
	if localRequest {
		if local.status != "" {
			return local.status, local.detail, true
		}
		if !local.forwarded {
			return "", "", false
		}
		if local.remoteRequestID != "" {
			remoteRequestID = local.remoteRequestID
		}
	}
	output, valid := client.cachedRead("status:"+requestID,
		shardBridgeRequest{Action: "admin_status", RequestID: remoteRequestID})
	if !valid {
		return "", "", false
	}
	return output.Status, output.Detail, output.Found
}
func (client *shardBridgeClient) OperationPending(requestID string) (bool, bool) {
	client.mu.Lock()
	local, localRequest := client.statuses[requestID]
	client.mu.Unlock()
	remoteRequestID := requestID
	if localRequest {
		if local.status != "" {
			return false, true
		}
		if !local.forwarded {
			return false, false
		}
		if local.remoteRequestID != "" {
			remoteRequestID = local.remoteRequestID
		}
	}
	output, valid := client.cachedRead("pending:"+requestID,
		shardBridgeRequest{Action: "admin_pending", RequestID: remoteRequestID})
	if !valid {
		return false, false
	}
	return output.Pending, output.Found
}
func (client *shardBridgeClient) DailyResourceGranted(team uint16, role string, now time.Time) bool {
	if team == 0 || strings.TrimSpace(role) == "" || now.IsZero() {
		return false
	}
	key := fmt.Sprintf("daily:%s:%d:%s", now.Format("20060102"), team,
		strings.ToLower(strings.TrimSpace(role)))
	output, valid := client.cachedRead(key, shardBridgeRequest{
		Action: "admin_daily_granted", TeamNumber: team, Role: role, NowUnixNano: now.UnixNano(),
	})
	return valid && output.Granted
}
