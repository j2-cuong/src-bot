// Package gsfightplan contains the immutable Phase 6 combat planning data.
//
//go:generate go run ../../tools/fightplangen -data ../../../docs/phase6/data -out data_generated.go
package gsfightplan

import "sort"

const SchemaVersion = "phase6-data-v2"

type Action string

const (
	ActionAlternateAttack Action = "alternate_attack"
	ActionAttack          Action = "attack"
	ActionControl         Action = "control"
	ActionDebuff          Action = "debuff"
	ActionFillerAttack    Action = "filler_attack"
	ActionHeal            Action = "heal"
	ActionPrimaryAttack   Action = "primary_attack"
	ActionSelfBuff        Action = "self_buff"
	ActionTeamBuff        Action = "team_buff"
)

type TargetMode string

const (
	TargetEnemy        TargetMode = "enemy"
	TargetLowestHPAlly TargetMode = "lowest_hp_ally"
	TargetSelf         TargetMode = "self"
)

type StateGate string

const (
	GateLearned                       StateGate = "learned"
	GateLearnedAndAllyInjured         StateGate = "learned and ally injured"
	GateLearnedAndGlobalIntervalReady StateGate = "learned and global interval ready"
	GateLearnedAndReady               StateGate = "learned and ready"
	GateReady                         StateGate = "ready"
	GateStateMissing                  StateGate = "state missing"
	GateStateMissingAndReady          StateGate = "state missing and ready"
	GateStateMissingOrReady           StateGate = "state missing or ready"
)

type PartyGate string

const (
	PartyGateNone                PartyGate = "none"
	PartyGateEmergencyHealBypass PartyGate = "emergency heal may bypass full-party buff gate"
	PartyGateFullPartyRequired   PartyGate = "full_party_required"
)

type BuffKind string

const (
	BuffAura BuffKind = "aura"
	BuffHeal BuffKind = "heal"
	BuffSelf BuffKind = "self_buff"
	BuffTeam BuffKind = "team_buff"
)

type DeathPolicy string

const (
	DeathAuraReselectAfterStableRevive DeathPolicy = "aura_reselect_after_stable_revive"
	DeathHealWhenNeeded                DeathPolicy = "heal_when_needed"
	DeathPreserveIfUnknown             DeathPolicy = "preserve_if_unknown"
	DeathReapplyIfStateAbsent          DeathPolicy = "reapply_if_state_absent"
)

type MantleMappingStatus string

const (
	MantleAmbiguous         MantleMappingStatus = "ambiguous"
	MantleVerifiedLevelBand MantleMappingStatus = "verified_level_band"
)

type BuildPolicy string

const (
	BuildBaselineOne           BuildPolicy = "baseline_one"
	BuildMandatoryMax          BuildPolicy = "mandatory_max"
	BuildMaxAll                BuildPolicy = "max_all"
	BuildRejectDataDefect      BuildPolicy = "reject_data_defect"
	BuildRouteMax              BuildPolicy = "route_max"
	BuildRouteMaxLow           BuildPolicy = "route_max_low"
	BuildSkipBusinessException BuildPolicy = "skip_business_exception"
)

type ManualTier string

const (
	ManualBeginner ManualTier = "beginner"
	ManualMiddle   ManualTier = "middle"
	ManualHigh     ManualTier = "high"
)

type CurvePoint struct {
	Level uint8
	Value float64
}

type SkillProfile struct {
	ID                         int32
	Name                       string
	ClassName                  string
	SkillType                  uint8
	StartSkillID               int32
	FactionLimit               uint8
	RouteLimit                 uint8
	SkillKind                  int16
	SkillStyle                 string
	Relation                   string
	IsDamage                   bool
	IsAura                     bool
	IsMelee                    bool
	TargetOnly                 bool
	AttackRadiusMPS            int32
	IgnoreDistance             bool
	SkillCostType              string
	CostValue                  int32
	BaseTimePerCastFrames      int32
	BaseTimePerCastHorseFrames int32
	StateTime                  int32
	NoClearOnDeath             bool
	IsExpSkill                 bool
	WeaponLimit                int16
	HorseLimit                 int16
	PeaceCanUse                bool
	ReqLevel                   uint8
	MaxLevel                   uint8
}

type RouteSkill struct {
	RouteKey    string
	FactionID   uint8
	FactionName string
	RouteID     uint8
	RouteName   string
	Slot        uint8
	SkillID     int32
	SkillName   string
	SourceValid bool
	ReqLevel    uint8
	MaxLevel    uint8
}

type BuildRule struct {
	RouteKey          string
	FactionID         uint8
	RouteID           uint8
	RouteName         string
	SkillID           int32
	SkillName         string
	ReqLevel          uint8
	MaxLevel          uint8
	FixedPolicy       BuildPolicy
	FixedTarget       uint8
	FixedPriority     uint16
	DynamicAttackTier bool
	DynamicPriority   uint16
	Reason            string
}

type SkillCurve struct {
	SkillID               int32
	SkillName             string
	ClassName             string
	AttackRadiusEffective int32
	Cooldown              []CurvePoint
	StateTime             []CurvePoint
	Cost                  []CurvePoint
	BaseTimePerCastFrames int32
	BaseStateTimeFrames   int32
	LuaFile               string
}

// At nội suy tuyến tính giá trị của đường cong COOLDOWN tại mức kỹ năng
// level. Giá trị đơn vị là giây. Không có điểm dữ liệu thì trả về 0; level
// thấp hơn điểm đầu tiên thì lấy điểm đầu tiên, cao hơn điểm cuối thì lấy
// điểm cuối cùng.
func (curve SkillCurve) At(level uint8) float64 {
	return curveAt(curve.Cooldown, level)
}

// StateTimeAt nội suy THỜI LƯỢNG TRẠNG THÁI (giây) mà skill để lại sau khi
// cast, đọc từ skill_statetime của script phái. Đây là con số quyết định khi
// nào một buff cần đắp lại — khác hẳn Cooldown, vốn chỉ là khoảng cách tối
// thiểu server cho phép giữa hai lần cast (skill_mintimepercast_v /
// TimePerCast). Thanh Phong Phù là ví dụ rõ nhất: cooldown 15 giây nhưng trạng
// thái kéo dài 180–305 giây tuỳ cấp.
func (curve SkillCurve) StateTimeAt(level uint8) float64 {
	return curveAt(curve.StateTime, level)
}

func curveAt(points []CurvePoint, level uint8) float64 {
	if len(points) == 0 {
		return 0
	}
	first := points[0]
	if level <= first.Level {
		return first.Value
	}
	last := points[len(points)-1]
	if level >= last.Level {
		return last.Value
	}
	for index := 1; index < len(points); index++ {
		right := points[index]
		if level > right.Level {
			continue
		}
		left := points[index-1]
		if left.Level == right.Level {
			return right.Value
		}
		ratio := float64(level-left.Level) / float64(right.Level-left.Level)
		return left.Value + (right.Value-left.Value)*ratio
	}
	return last.Value
}

type RotationRule struct {
	RouteKey          string
	RouteName         string
	Priority          uint16
	MinLevel          uint8
	MaxLevel          uint8
	SkillID           int32
	SkillName         string
	Action            Action
	TargetMode        TargetMode
	AttackRadiusMPS   int32
	IgnoreDistance    bool
	EffectiveCooldown string
	StateGate         StateGate
	PartyGate         PartyGate
	Notes             string
}

type BuffRule struct {
	RouteKey          string
	RouteName         string
	SkillID           int32
	SkillName         string
	Kind              BuffKind
	Activation        string
	Target            string
	FullPartyGate     bool
	StateSource       string
	EffectSkillIDs    []int32
	DeathPolicy       DeathPolicy
	ReapplyAfterDeath string
	Notes             string
}

type ManualRule struct {
	RouteKey                 string
	FactionID                uint8
	RouteID                  uint8
	RouteName                string
	FactionSeries            uint8
	SeriesBranch             string
	ManualTier               ManualTier
	PlayerLevel              uint8
	Genre                    uint8
	Detail                   uint16
	Particular               uint16
	ItemLevel                uint8
	ItemName                 string
	ItemValue                int32
	GrantedSkillIDs          []int32
	SourceScript             string
	CurrencyTemplate         string
	CurrencyCount            uint16
	PaidRequiredFreeBagCells uint8
	FreeVariantScript        string
	FreeVariantTask3028Min   int32
	FreeVariantLevelMin      uint8
	FreeRequiredFreeBagCells uint8
}

type FormationRule struct {
	TriggerLevel     uint8
	ResourceTemplate string
	ResourceTarget   uint16
	BookTemplate     string
	BookName         string
	SelectionGroup   string
	SelectionName    string
	ResultTemplate   string
	EquipSlot        uint8
	WorkflowOwner    string
	Notes            string
}

type MantleMapping struct {
	ResourceID         uint16
	Status             MantleMappingStatus
	MantleRank         uint8
	MinItemLevel       uint8
	MaxItemLevel       uint8
	RepresentativeName string
	SourceRows         uint16
}

type Data struct {
	SchemaVersion      string
	SourceSHA256       string
	Profiles           []SkillProfile
	Catalog            []RouteSkill
	UnsupportedCatalog []RouteSkill
	Builds             []BuildRule
	Curves             []SkillCurve
	Rotations          []RotationRule
	Buffs              []BuffRule
	Manuals            []ManualRule
	Formations         []FormationRule
	Mantles            []MantleMapping
}

// Profile returns a profile without allocating a lookup map. Generated profiles
// are sorted by ID, so this remains O(log n) and safe to share across all bots.
func (d *Data) Profile(skillID int32) (SkillProfile, bool) {
	index := sort.Search(len(d.Profiles), func(i int) bool { return d.Profiles[i].ID >= skillID })
	if index == len(d.Profiles) || d.Profiles[index].ID != skillID {
		return SkillProfile{}, false
	}
	return d.Profiles[index], true
}

func (d *Data) Curve(skillID int32) (SkillCurve, bool) {
	index := sort.Search(len(d.Curves), func(i int) bool { return d.Curves[i].SkillID >= skillID })
	if index == len(d.Curves) || d.Curves[index].SkillID != skillID {
		return SkillCurve{}, false
	}
	return d.Curves[index], true
}
