package main

import (
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/botlog"
)

// Keep enough endpoint slots for a 500-account fleet plus handoff/rolling
// endpoint churn. Returning nil after a small fixed cap silently disables the
// per-GS packet and combat-cost guards for every later endpoint.
const maxTrackedGameServers = 1024

// gsPacketBudgetRegistry keeps an optional token bucket per remote GS
// endpoint. The existing process bucket remains the aggregate safety net;
// this layer prevents one busy GS from consuming the whole process budget.
type gsPacketBudgetRegistry struct {
	mu          sync.Mutex
	rate        int
	burst       int
	combatRate  int
	combatBurst int
	interval    time.Duration
	byServer    map[string]*gsPacketBudget
}

type gsPacketBudget struct {
	limiter *botbehavior.PacketLimiter
	combat  *gsCombatCostBudget
	metrics *gsNetworkMetrics
}

func newGSPacketBudgetRegistry(rate, burst, combatRate, combatBurst int,
	intervals ...time.Duration) *gsPacketBudgetRegistry {
	interval := time.Minute
	if len(intervals) > 0 && intervals[0] > 0 {
		interval = intervals[0]
	}
	return &gsPacketBudgetRegistry{
		rate: rate, burst: burst, combatRate: combatRate, combatBurst: combatBurst, interval: interval,
		byServer: make(map[string]*gsPacketBudget),
	}
}

func (registry *gsPacketBudgetRegistry) For(address net.Addr) *gsPacketBudget {
	if registry == nil || address == nil {
		return nil
	}
	key := strings.TrimSpace(address.String())
	if key == "" {
		return nil
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if budget := registry.byServer[key]; budget != nil {
		return budget
	}
	if len(registry.byServer) >= maxTrackedGameServers {
		return nil
	}
	budget := &gsPacketBudget{
		limiter: botbehavior.NewPacketLimiter(registry.rate, registry.burst),
		combat:  newGSCombatCostBudget(registry.combatRate, registry.combatBurst),
		metrics: newGSNetworkMetrics(key, registry.interval),
	}
	registry.byServer[key] = budget
	return budget
}

const networkMetricLaneCount = 3

type gsNetworkMetrics struct {
	endpoint   string
	interval   time.Duration
	lastReport atomic.Int64
	reportMu   sync.Mutex

	activeSessions  atomic.Int64
	sessionsStarted atomic.Uint64
	sessionsEnded   atomic.Uint64

	allowed                    [networkMetricLaneCount]atomic.Uint64
	throttledGS                [networkMetricLaneCount]atomic.Uint64
	throttledProcess           [networkMetricLaneCount]atomic.Uint64
	combatCostAllowed          atomic.Uint64
	combatCostThrottled        atomic.Uint64
	combatWorkUnitsAllowed     atomic.Uint64
	combatScheduleUnitsAllowed atomic.Uint64
	combatWorkUnitsThrottled   atomic.Uint64

	packetsIn  atomic.Uint64
	bytesIn    atomic.Uint64
	framesIn   atomic.Uint64
	packetsOut atomic.Uint64
	bytesOut   atomic.Uint64

	readWakes        atomic.Uint64
	partialReadWakes atomic.Uint64
	sendFailures     atomic.Uint64
	sendRejected     atomic.Uint64
	exemptPackets    atomic.Uint64

	protocolUnknown    atomic.Uint64
	protocolDesync     atomic.Uint64
	protocolAnomalies  atomic.Uint64
	protocolFailClosed atomic.Uint64

	reconnects        atomic.Uint64
	reconnectNetwork  atomic.Uint64
	reconnectTimeout  atomic.Uint64
	reconnectProtocol atomic.Uint64
	reconnectRecovery atomic.Uint64
	reconnectLicense  atomic.Uint64
	reconnectOther    atomic.Uint64
	previous          gsNetworkWindow
}

type gsNetworkWindow struct {
	packetsIn, bytesIn, packetsOut, bytesOut uint64
	sendFailures, sendRejected               uint64
	readWakes, partialReadWakes              uint64
	allowed                                  [networkMetricLaneCount]uint64
	throttledGS                              [networkMetricLaneCount]uint64
	throttledProcess                         [networkMetricLaneCount]uint64
	combatCostAllowed, combatCostThrottled   uint64
	combatWorkUnitsAllowed                   uint64
	combatScheduleUnitsAllowed               uint64
	combatWorkUnitsThrottled                 uint64
	protocolUnknown, protocolDesync          uint64
	protocolAnomalies, protocolFailClosed    uint64
	reconnects, reconnectNetwork             uint64
	reconnectTimeout, reconnectProtocol      uint64
	reconnectRecovery, reconnectLicense      uint64
	reconnectOther                           uint64
}

func newGSNetworkMetrics(endpoint string, interval time.Duration) *gsNetworkMetrics {
	if interval <= 0 {
		interval = time.Minute
	}
	metrics := &gsNetworkMetrics{endpoint: endpoint, interval: interval}
	metrics.lastReport.Store(time.Now().UnixNano())
	return metrics
}

func (metrics *gsNetworkMetrics) sessionStarted() {
	if metrics == nil {
		return
	}
	metrics.sessionsStarted.Add(1)
	metrics.activeSessions.Add(1)
}

func (metrics *gsNetworkMetrics) sessionEnded(class reconnectClass) {
	if metrics == nil {
		return
	}
	metrics.sessionsEnded.Add(1)
	metrics.activeSessions.Add(-1)
	if class == reconnectNone {
		return
	}
	metrics.reconnects.Add(1)
	switch class {
	case reconnectNetwork:
		metrics.reconnectNetwork.Add(1)
	case reconnectTimeout:
		metrics.reconnectTimeout.Add(1)
	case reconnectProtocol:
		metrics.reconnectProtocol.Add(1)
	case reconnectRecovery:
		metrics.reconnectRecovery.Add(1)
	case reconnectLicense:
		metrics.reconnectLicense.Add(1)
	default:
		metrics.reconnectOther.Add(1)
	}
}

func networkMetricLane(lane botbehavior.PacketLane) int {
	switch lane {
	case botbehavior.PacketLaneCombat:
		return 0
	case botbehavior.PacketLaneMovement:
		return 1
	default:
		return 2
	}
}

func (metrics *gsNetworkMetrics) packetAllowed(lane botbehavior.PacketLane) {
	if metrics != nil {
		metrics.allowed[networkMetricLane(lane)].Add(1)
	}
}

func (metrics *gsNetworkMetrics) packetThrottled(lane botbehavior.PacketLane, perGS bool) {
	if metrics == nil {
		return
	}
	index := networkMetricLane(lane)
	if perGS {
		metrics.throttledGS[index].Add(1)
		return
	}
	metrics.throttledProcess[index].Add(1)
}

func (metrics *gsNetworkMetrics) combatCostResult(workUnits uint32, scheduleUnits uint16, allowed bool) {
	if metrics == nil {
		return
	}
	if allowed {
		metrics.combatCostAllowed.Add(1)
		metrics.combatWorkUnitsAllowed.Add(uint64(workUnits))
		metrics.combatScheduleUnitsAllowed.Add(uint64(scheduleUnits))
		return
	}
	metrics.combatCostThrottled.Add(1)
	metrics.combatWorkUnitsThrottled.Add(uint64(workUnits))
}

func (metrics *gsNetworkMetrics) received(frameBytes, packetCount int) {
	if metrics == nil {
		return
	}
	metrics.framesIn.Add(1)
	if frameBytes > 0 {
		metrics.bytesIn.Add(uint64(frameBytes))
	}
	if packetCount > 0 {
		metrics.packetsIn.Add(uint64(packetCount))
	}
}

func (metrics *gsNetworkMetrics) sent(packetBytes int) {
	if metrics == nil {
		return
	}
	metrics.packetsOut.Add(1)
	if packetBytes > 0 {
		metrics.bytesOut.Add(uint64(packetBytes))
	}
}

func (metrics *gsNetworkMetrics) protocolAnomaly(unknown, desync, anomalies int, failClosed bool) {
	if metrics == nil {
		return
	}
	if unknown > 0 {
		metrics.protocolUnknown.Add(uint64(unknown))
	}
	if desync > 0 {
		metrics.protocolDesync.Add(uint64(desync))
	}
	if anomalies > 0 {
		metrics.protocolAnomalies.Add(uint64(anomalies))
	}
	if failClosed {
		metrics.protocolFailClosed.Add(1)
	}
}

func (metrics *gsNetworkMetrics) windowSnapshot() gsNetworkWindow {
	if metrics == nil {
		return gsNetworkWindow{}
	}
	snapshot := gsNetworkWindow{
		packetsIn: metrics.packetsIn.Load(), bytesIn: metrics.bytesIn.Load(),
		packetsOut: metrics.packetsOut.Load(), bytesOut: metrics.bytesOut.Load(),
		sendFailures: metrics.sendFailures.Load(), sendRejected: metrics.sendRejected.Load(),
		readWakes: metrics.readWakes.Load(), partialReadWakes: metrics.partialReadWakes.Load(),
		protocolUnknown: metrics.protocolUnknown.Load(), protocolDesync: metrics.protocolDesync.Load(),
		protocolAnomalies:  metrics.protocolAnomalies.Load(),
		protocolFailClosed: metrics.protocolFailClosed.Load(),
		reconnects:         metrics.reconnects.Load(), reconnectNetwork: metrics.reconnectNetwork.Load(),
		reconnectTimeout: metrics.reconnectTimeout.Load(), reconnectProtocol: metrics.reconnectProtocol.Load(),
		reconnectRecovery: metrics.reconnectRecovery.Load(), reconnectLicense: metrics.reconnectLicense.Load(),
		reconnectOther:             metrics.reconnectOther.Load(),
		combatCostAllowed:          metrics.combatCostAllowed.Load(),
		combatCostThrottled:        metrics.combatCostThrottled.Load(),
		combatWorkUnitsAllowed:     metrics.combatWorkUnitsAllowed.Load(),
		combatScheduleUnitsAllowed: metrics.combatScheduleUnitsAllowed.Load(),
		combatWorkUnitsThrottled:   metrics.combatWorkUnitsThrottled.Load(),
	}
	for index := 0; index < networkMetricLaneCount; index++ {
		snapshot.allowed[index] = metrics.allowed[index].Load()
		snapshot.throttledGS[index] = metrics.throttledGS[index].Load()
		snapshot.throttledProcess[index] = metrics.throttledProcess[index].Load()
	}
	return snapshot
}

func networkWindowDelta(current, previous gsNetworkWindow) gsNetworkWindow {
	delta := gsNetworkWindow{
		packetsIn:                  current.packetsIn - previous.packetsIn,
		bytesIn:                    current.bytesIn - previous.bytesIn,
		packetsOut:                 current.packetsOut - previous.packetsOut,
		bytesOut:                   current.bytesOut - previous.bytesOut,
		sendFailures:               current.sendFailures - previous.sendFailures,
		sendRejected:               current.sendRejected - previous.sendRejected,
		readWakes:                  current.readWakes - previous.readWakes,
		partialReadWakes:           current.partialReadWakes - previous.partialReadWakes,
		protocolUnknown:            current.protocolUnknown - previous.protocolUnknown,
		protocolDesync:             current.protocolDesync - previous.protocolDesync,
		protocolAnomalies:          current.protocolAnomalies - previous.protocolAnomalies,
		protocolFailClosed:         current.protocolFailClosed - previous.protocolFailClosed,
		reconnects:                 current.reconnects - previous.reconnects,
		reconnectNetwork:           current.reconnectNetwork - previous.reconnectNetwork,
		reconnectTimeout:           current.reconnectTimeout - previous.reconnectTimeout,
		reconnectProtocol:          current.reconnectProtocol - previous.reconnectProtocol,
		reconnectRecovery:          current.reconnectRecovery - previous.reconnectRecovery,
		reconnectLicense:           current.reconnectLicense - previous.reconnectLicense,
		reconnectOther:             current.reconnectOther - previous.reconnectOther,
		combatCostAllowed:          current.combatCostAllowed - previous.combatCostAllowed,
		combatCostThrottled:        current.combatCostThrottled - previous.combatCostThrottled,
		combatWorkUnitsAllowed:     current.combatWorkUnitsAllowed - previous.combatWorkUnitsAllowed,
		combatScheduleUnitsAllowed: current.combatScheduleUnitsAllowed - previous.combatScheduleUnitsAllowed,
		combatWorkUnitsThrottled:   current.combatWorkUnitsThrottled - previous.combatWorkUnitsThrottled,
	}
	for index := 0; index < networkMetricLaneCount; index++ {
		delta.allowed[index] = current.allowed[index] - previous.allowed[index]
		delta.throttledGS[index] = current.throttledGS[index] - previous.throttledGS[index]
		delta.throttledProcess[index] = current.throttledProcess[index] - previous.throttledProcess[index]
	}
	return delta
}

func (metrics *gsNetworkMetrics) maybeReport(log *botlog.Logger, now time.Time) {
	if metrics == nil || log == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	current := now.UnixNano()
	var previousReport int64
	for {
		previous := metrics.lastReport.Load()
		if previous != 0 && current-previous < metrics.interval.Nanoseconds() {
			return
		}
		if metrics.lastReport.CompareAndSwap(previous, current) {
			previousReport = previous
			break
		}
	}
	metrics.reportMu.Lock()
	total := metrics.windowSnapshot()
	window := networkWindowDelta(total, metrics.previous)
	metrics.previous = total
	metrics.reportMu.Unlock()
	log.Event("SOAK_NETWORK_SUMMARY",
		"scope", "gs", "process_id", os.Getpid(),
		"gs_endpoint", metrics.endpoint,
		"window_ms", time.Duration(current-previousReport).Milliseconds(),
		"active_sessions", metrics.activeSessions.Load(),
		"sessions_started_total", metrics.sessionsStarted.Load(),
		"sessions_ended_total", metrics.sessionsEnded.Load(),
		"packets_in_total", total.packetsIn, "packets_in_window", window.packetsIn,
		"bytes_in_total", total.bytesIn, "bytes_in_window", window.bytesIn,
		"frames_in_total", metrics.framesIn.Load(),
		"packets_out_total", total.packetsOut, "packets_out_window", window.packetsOut,
		"bytes_out_total", total.bytesOut, "bytes_out_window", window.bytesOut,
		"send_failures_total", total.sendFailures, "send_failures_window", window.sendFailures,
		"send_rejected_total", total.sendRejected, "send_rejected_window", window.sendRejected,
		"read_wakes_total", total.readWakes, "read_wakes_window", window.readWakes,
		"partial_read_wakes_total", total.partialReadWakes,
		"partial_read_wakes_window", window.partialReadWakes,
		"exempt_packets_total", metrics.exemptPackets.Load(),
		"allowed_combat_total", total.allowed[0], "allowed_combat_window", window.allowed[0],
		"combat_cost_allowed_total", total.combatCostAllowed,
		"combat_cost_allowed_window", window.combatCostAllowed,
		"combat_cost_throttled_total", total.combatCostThrottled,
		"combat_cost_throttled_window", window.combatCostThrottled,
		"combat_work_units_allowed_total", total.combatWorkUnitsAllowed,
		"combat_work_units_allowed_window", window.combatWorkUnitsAllowed,
		"combat_schedule_units_allowed_total", total.combatScheduleUnitsAllowed,
		"combat_schedule_units_allowed_window", window.combatScheduleUnitsAllowed,
		"combat_work_units_throttled_total", total.combatWorkUnitsThrottled,
		"combat_work_units_throttled_window", window.combatWorkUnitsThrottled,
		"allowed_movement_total", total.allowed[1], "allowed_movement_window", window.allowed[1],
		"allowed_other_total", total.allowed[2], "allowed_other_window", window.allowed[2],
		"throttled_gs_combat_total", total.throttledGS[0],
		"throttled_gs_combat_window", window.throttledGS[0],
		"throttled_gs_movement_total", total.throttledGS[1],
		"throttled_gs_movement_window", window.throttledGS[1],
		"throttled_gs_other_total", total.throttledGS[2],
		"throttled_gs_other_window", window.throttledGS[2],
		"throttled_process_combat_total", total.throttledProcess[0],
		"throttled_process_combat_window", window.throttledProcess[0],
		"throttled_process_movement_total", total.throttledProcess[1],
		"throttled_process_movement_window", window.throttledProcess[1],
		"throttled_process_other_total", total.throttledProcess[2],
		"throttled_process_other_window", window.throttledProcess[2],
		"protocol_unknown_total", total.protocolUnknown, "protocol_unknown_window", window.protocolUnknown,
		"protocol_desync_total", total.protocolDesync, "protocol_desync_window", window.protocolDesync,
		"protocol_anomalies_total", total.protocolAnomalies,
		"protocol_anomalies_window", window.protocolAnomalies,
		"protocol_fail_closed_total", total.protocolFailClosed,
		"protocol_fail_closed_window", window.protocolFailClosed,
		"reconnects_total", total.reconnects, "reconnects_window", window.reconnects,
		"reconnect_network_total", total.reconnectNetwork,
		"reconnect_network_window", window.reconnectNetwork,
		"reconnect_timeout_total", total.reconnectTimeout,
		"reconnect_timeout_window", window.reconnectTimeout,
		"reconnect_protocol_total", total.reconnectProtocol,
		"reconnect_protocol_window", window.reconnectProtocol,
		"reconnect_recovery_total", total.reconnectRecovery,
		"reconnect_recovery_window", window.reconnectRecovery,
		"reconnect_license_total", total.reconnectLicense,
		"reconnect_license_window", window.reconnectLicense,
		"reconnect_other_total", total.reconnectOther,
		"reconnect_other_window", window.reconnectOther)
}
