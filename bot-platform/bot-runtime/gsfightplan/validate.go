package gsfightplan

import (
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
)

var activeRoutes = []string{
	"1:1", "2:1", "3:2", "4:1", "4:2", "5:2", "6:1", "6:2", "7:1",
	"7:2", "8:2", "9:1", "10:1", "10:2", "11:1", "11:2", "12:1", "12:2",
}

var unsupportedRoutes = []string{"1:2", "2:2", "3:1", "5:1", "8:1", "9:2"}

type validationErrors []string

func (v *validationErrors) add(format string, args ...any) {
	*v = append(*v, fmt.Sprintf(format, args...))
}

func (v validationErrors) err() error {
	if len(v) == 0 {
		return nil
	}
	sort.Strings(v)
	return fmt.Errorf("fight plan validation failed (%d problems):\n- %s", len(v), strings.Join(v, "\n- "))
}

// Validate applies all source-derived Phase 6 invariants without reading files
// or mutating the supplied data.
func Validate(data Data) error {
	var problems validationErrors
	validateMetadata(data, &problems)
	profiles := validateProfiles(data.Profiles, &problems)
	validateCurves(data.Curves, profiles, &problems)
	active := validateCatalog("catalog", data.Catalog, activeRoutes, 217, profiles, &problems)
	validateCatalog("unsupported catalog", data.UnsupportedCatalog, unsupportedRoutes, 72, profiles, &problems)
	validateBuilds(data.Builds, active, profiles, &problems)
	manualSkills := validateManuals(data.Manuals, profiles, &problems)
	requiredBuffs := validateRotations(data.Rotations, active, manualSkills, profiles, data.Curves, &problems)
	validateBuffs(data.Buffs, active, manualSkills, profiles, requiredBuffs, &problems)
	validateFormations(data.Formations, &problems)
	validateMantles(data.Mantles, &problems)
	return problems.err()
}

func validateMetadata(data Data, problems *validationErrors) {
	if data.SchemaVersion != SchemaVersion {
		problems.add("schema version %q, want %q", data.SchemaVersion, SchemaVersion)
	}
	decoded, err := hex.DecodeString(data.SourceSHA256)
	if err != nil || len(decoded) != 32 || len(data.SourceSHA256) != 64 {
		problems.add("source SHA256 must be 64 lowercase hexadecimal characters")
	}
	if data.SourceSHA256 != strings.ToLower(data.SourceSHA256) {
		problems.add("source SHA256 must be lowercase")
	}
}

func validateProfiles(rows []SkillProfile, problems *validationErrors) map[int32]SkillProfile {
	if len(rows) < 313 {
		problems.add("profiles: got %d rows, want at least 313 source and effect profiles", len(rows))
	}
	styles := stringSet("", "aurarangemagicattack", "curse", "defendcurse", "disable", "initiativeattackassistant", "initiativeattackassistantally", "initiativedefendassistant", "initiativedefendassistantally", "initiativefightassistant", "initiativefightassistantally", "meleephysicalattack", "nonpcskill", "rangemagicattack", "rangephysicalattack", "specialattack", "stolenassistant", "trap")
	relations := stringSet("", "ally", "allynodialoger", "allynoself", "camp", "enemy", "enemynonpc", "npc", "npcteam", "revivable", "self", "selfnothide", "team", "teamnoself")
	costTypes := stringSet("0", "1", "2")
	result := make(map[int32]SkillProfile, len(rows))
	var previous int32
	for index, row := range rows {
		where := fmt.Sprintf("profiles[%d] skill %d", index, row.ID)
		if row.ID <= 0 {
			problems.add("%s: non-positive ID", where)
		}
		if index > 0 && row.ID <= previous {
			problems.add("%s: IDs are not strictly sorted", where)
		}
		previous = row.ID
		if _, exists := result[row.ID]; exists {
			problems.add("%s: duplicate ID", where)
		}
		result[row.ID] = row
		if strings.TrimSpace(row.Name) == "" || strings.TrimSpace(row.ClassName) == "" {
			problems.add("%s: name and class name are required", where)
		}
		if row.SkillKind != 0 && row.SkillKind != 4 && row.SkillKind != 8 {
			problems.add("%s: unknown skill kind %d", where, row.SkillKind)
		}
		if row.SkillType < 1 || row.SkillType > 6 {
			problems.add("%s: unknown skill type %d", where, row.SkillType)
		}
		if row.StartSkillID == row.ID {
			problems.add("%s: start skill cannot reference itself", where)
		}
		if row.FactionLimit > 12 || row.RouteLimit > 2 || (row.RouteLimit != 0 && row.FactionLimit == 0) {
			problems.add("%s: invalid faction/route limit %d/%d", where, row.FactionLimit, row.RouteLimit)
		}
		if !styles[row.SkillStyle] {
			problems.add("%s: unknown skill style %q", where, row.SkillStyle)
		}
		if !relations[row.Relation] {
			problems.add("%s: unknown relation %q", where, row.Relation)
		}
		if !costTypes[row.SkillCostType] {
			problems.add("%s: unknown cost type %q", where, row.SkillCostType)
		}
	}
	return result
}

func validateCurves(rows []SkillCurve, profiles map[int32]SkillProfile, problems *validationErrors) {
	if len(rows) != len(profiles) {
		problems.add("curves: got %d rows, want one for each of %d profiles", len(rows), len(profiles))
	}
	seen := make(map[int32]bool, len(rows))
	var previous int32
	for index, row := range rows {
		where := fmt.Sprintf("curves[%d] skill %d", index, row.SkillID)
		if index > 0 && row.SkillID <= previous {
			problems.add("%s: IDs are not strictly sorted", where)
		}
		previous = row.SkillID
		profile, ok := profiles[row.SkillID]
		if !ok {
			problems.add("%s: missing profile", where)
		} else if row.ClassName != profile.ClassName {
			problems.add("%s: class %q does not match profile %q", where, row.ClassName, profile.ClassName)
		}
		if seen[row.SkillID] {
			problems.add("%s: duplicate skill", where)
		}
		seen[row.SkillID] = true
		validateCurve(where+" cooldown", row.Cooldown, problems)
		validateCurve(where+" state", row.StateTime, problems)
		validateCurve(where+" cost", row.Cost, problems)
		if row.SkillID == 845 && len(row.Cooldown) != 0 {
			problems.add("%s: skill 845 must not have a private cooldown", where)
		}
	}
	for id := range profiles {
		if !seen[id] {
			problems.add("curves: missing skill %d", id)
		}
	}
}

func validateCurve(where string, points []CurvePoint, problems *validationErrors) {
	var previous uint8
	for index, point := range points {
		if point.Level == 0 || (index > 0 && point.Level <= previous) {
			problems.add("%s: levels must be positive and strictly ascending", where)
			break
		}
		if math.IsNaN(point.Value) || math.IsInf(point.Value, 0) {
			problems.add("%s: value must be finite", where)
		}
		previous = point.Level
	}
}

type catalogKey struct {
	route string
	skill int32
}

func validateCatalog(label string, rows []RouteSkill, routes []string, wantRows int, profiles map[int32]SkillProfile, problems *validationErrors) map[catalogKey]RouteSkill {
	if len(rows) != wantRows {
		problems.add("%s: got %d rows, want %d", label, len(rows), wantRows)
	}
	wantedRoutes := stringSet(routes...)
	seenRoutes := make(map[string]bool, len(routes))
	seenSlots := make(map[string]map[uint8]bool)
	result := make(map[catalogKey]RouteSkill, len(rows))
	invalid := 0
	for index, row := range rows {
		where := fmt.Sprintf("%s[%d] route %s skill %d", label, index, row.RouteKey, row.SkillID)
		if !wantedRoutes[row.RouteKey] {
			problems.add("%s: route is outside the declared set", where)
		}
		if row.RouteKey != fmt.Sprintf("%d:%d", row.FactionID, row.RouteID) {
			problems.add("%s: route key does not match faction/route IDs", where)
		}
		seenRoutes[row.RouteKey] = true
		if seenSlots[row.RouteKey] == nil {
			seenSlots[row.RouteKey] = make(map[uint8]bool)
		}
		if row.Slot == 0 || seenSlots[row.RouteKey][row.Slot] {
			problems.add("%s: slot must be positive and unique", where)
		}
		seenSlots[row.RouteKey][row.Slot] = true
		key := catalogKey{row.RouteKey, row.SkillID}
		if _, exists := result[key]; exists {
			problems.add("%s: duplicate route/skill", where)
		}
		result[key] = row
		if !row.SourceValid {
			invalid++
			if label != "catalog" || row.RouteKey != "12:2" || row.SkillID != 1662 {
				problems.add("%s: unexpected invalid source row", where)
			}
			continue
		}
		profile, ok := profiles[row.SkillID]
		if !ok {
			problems.add("%s: missing profile", where)
		} else {
			if row.SkillName != profile.Name || row.ReqLevel != profile.ReqLevel || row.MaxLevel != profile.MaxLevel {
				problems.add("%s: catalog fields do not match profile", where)
			}
			if profile.MaxLevel == 0 {
				problems.add("%s: executable catalog skill has zero max level", where)
			}
		}
	}
	for _, route := range routes {
		if !seenRoutes[route] {
			problems.add("%s: missing route %s", label, route)
		}
		slots := seenSlots[route]
		for slot := uint8(1); slot <= uint8(len(slots)); slot++ {
			if !slots[slot] {
				problems.add("%s: route %s slots are not contiguous", label, route)
				break
			}
		}
	}
	if label == "catalog" && invalid != 1 {
		problems.add("catalog: got %d invalid source rows, want only skill 1662", invalid)
	}
	if label != "catalog" && invalid != 0 {
		problems.add("%s: unsupported reference rows must still be source-valid", label)
	}
	return result
}

func validateBuilds(rows []BuildRule, catalog map[catalogKey]RouteSkill, profiles map[int32]SkillProfile, problems *validationErrors) {
	if len(rows) != 217 {
		problems.add("builds: got %d rows, want 217", len(rows))
	}
	policies := map[BuildPolicy]bool{BuildBaselineOne: true, BuildMandatoryMax: true, BuildMaxAll: true, BuildRejectDataDefect: true, BuildRouteMax: true, BuildRouteMaxLow: true, BuildSkipBusinessException: true}
	seen := make(map[catalogKey]bool, len(rows))
	dynamic := make(map[catalogKey]BuildRule)
	for index, row := range rows {
		where := fmt.Sprintf("builds[%d] route %s skill %d", index, row.RouteKey, row.SkillID)
		key := catalogKey{row.RouteKey, row.SkillID}
		catalogRow, ok := catalog[key]
		if !ok {
			problems.add("%s: missing catalog row", where)
		}
		if seen[key] {
			problems.add("%s: duplicate route/skill", where)
		}
		seen[key] = true
		if !policies[row.FixedPolicy] {
			problems.add("%s: unknown policy %q", where, row.FixedPolicy)
		}
		profile, profileOK := profiles[row.SkillID]
		if (profileOK && profile.IsExpSkill || ok && !catalogRow.SourceValid) && row.FixedTarget > 0 {
			problems.add("%s: EXP or invalid skills cannot receive allocation", where)
		}
		if row.FixedTarget > row.MaxLevel {
			problems.add("%s: target %d exceeds max %d", where, row.FixedTarget, row.MaxLevel)
		}
		if row.DynamicAttackTier {
			dynamic[key] = row
		}
	}
	for key := range catalog {
		if !seen[key] {
			problems.add("builds: missing route %s skill %d", key.route, key.skill)
		}
	}
	assertBuild := func(id int32, policy BuildPolicy, target uint8) {
		row, ok := findBuild(rows, "12:2", id)
		if !ok || row.FixedPolicy != policy || row.FixedTarget != target || row.FixedPriority != 999 {
			problems.add("builds: skill %d must use %s target %d priority 999", id, policy, target)
		}
	}
	assertBuild(1662, BuildRejectDataDefect, 0)
	assertBuild(866, BuildSkipBusinessException, 0)
	for _, id := range []int32{59, 62, 66} {
		if row, ok := dynamic[catalogKey{"3:2", id}]; !ok || row.DynamicPriority != 40 {
			problems.add("builds: skill %d must be a Tụ Tiễn dynamic tier at priority 40", id)
		}
	}
	if len(dynamic) == 0 {
		problems.add("builds: no dynamic attack tiers")
	}
}

func findBuild(rows []BuildRule, route string, id int32) (BuildRule, bool) {
	for _, row := range rows {
		if row.RouteKey == route && row.SkillID == id {
			return row, true
		}
	}
	return BuildRule{}, false
}

func validateManuals(rows []ManualRule, profiles map[int32]SkillProfile, problems *validationErrors) map[catalogKey]bool {
	if len(rows) != 54 {
		problems.add("manuals: got %d rows, want 54", len(rows))
	}
	tiers := map[ManualTier]bool{ManualBeginner: true, ManualMiddle: true, ManualHigh: true}
	seen := make(map[string]bool, len(rows))
	routeTiers := make(map[string]int)
	grants := make(map[catalogKey]bool)
	for index, row := range rows {
		where := fmt.Sprintf("manuals[%d] route %s tier %s", index, row.RouteKey, row.ManualTier)
		if !stringSet(activeRoutes...)[row.RouteKey] {
			problems.add("%s: unsupported route", where)
		}
		if row.RouteKey != fmt.Sprintf("%d:%d", row.FactionID, row.RouteID) {
			problems.add("%s: route key does not match faction/route IDs", where)
		}
		if !tiers[row.ManualTier] {
			problems.add("%s: unknown tier", where)
		}
		key := fmt.Sprintf("%s/%s", row.RouteKey, row.ManualTier)
		if seen[key] {
			problems.add("%s: duplicate route/tier", where)
		}
		seen[key] = true
		routeTiers[row.RouteKey]++
		wantParticular := uint16((int(row.FactionID)-1)*2 + int(row.RouteID))
		if row.Particular != wantParticular {
			problems.add("%s: particular %d, want %d", where, row.Particular, wantParticular)
		}
		if len(row.GrantedSkillIDs) != 1 {
			problems.add("%s: got %d granted skills, want exactly 1", where, len(row.GrantedSkillIDs))
		}
		for _, id := range row.GrantedSkillIDs {
			profile, ok := profiles[id]
			if !ok {
				problems.add("%s: granted skill %d has no profile", where, id)
			} else if profile.MaxLevel == 0 {
				problems.add("%s: granted skill %d has zero max level", where, id)
			}
			grants[catalogKey{row.RouteKey, id}] = true
		}
		switch row.ManualTier {
		case ManualBeginner:
			if row.PlayerLevel != 20 || row.ItemLevel != 1 || row.CurrencyTemplate != "" || row.CurrencyCount != 0 || row.PaidRequiredFreeBagCells != 0 || row.FreeRequiredFreeBagCells != 0 {
				problems.add("%s: beginner guard fields are not canonical", where)
			}
		case ManualMiddle:
			if row.PlayerLevel != 70 || row.ItemLevel != 2 || row.CurrencyTemplate != "18/1/205/1" || row.CurrencyCount != 150 || row.PaidRequiredFreeBagCells != 0 || row.FreeVariantTask3028Min != 3000 || row.FreeVariantLevelMin != 70 || row.FreeRequiredFreeBagCells != 0 {
				problems.add("%s: middle guard fields are not canonical", where)
			}
		case ManualHigh:
			if row.PlayerLevel != 100 || row.ItemLevel != 3 || row.CurrencyTemplate != "18/1/553/1" || row.CurrencyCount != 150 || row.PaidRequiredFreeBagCells != 5 || row.FreeVariantTask3028Min != 80000 || row.FreeVariantLevelMin != 100 || row.FreeRequiredFreeBagCells != 2 {
				problems.add("%s: high paid/free bag guards are not canonical", where)
			}
		}
	}
	for _, route := range activeRoutes {
		if routeTiers[route] != 3 {
			problems.add("manuals: route %s has %d tiers, want 3", route, routeTiers[route])
		}
	}
	return grants
}

func validateRotations(rows []RotationRule, catalog map[catalogKey]RouteSkill, manualSkills map[catalogKey]bool, profiles map[int32]SkillProfile, curves []SkillCurve, problems *validationErrors) map[catalogKey]bool {
	if len(rows) != 87 {
		problems.add("rotations: got %d rows, want 87", len(rows))
	}
	actions := map[Action]bool{ActionAlternateAttack: true, ActionAttack: true, ActionControl: true, ActionDebuff: true, ActionFillerAttack: true, ActionHeal: true, ActionPrimaryAttack: true, ActionSelfBuff: true, ActionTeamBuff: true}
	targets := map[TargetMode]bool{TargetEnemy: true, TargetLowestHPAlly: true, TargetSelf: true}
	states := map[StateGate]bool{GateLearned: true, GateLearnedAndAllyInjured: true, GateLearnedAndGlobalIntervalReady: true, GateLearnedAndReady: true, GateReady: true, GateStateMissing: true, GateStateMissingAndReady: true, GateStateMissingOrReady: true}
	parties := map[PartyGate]bool{PartyGateNone: true, PartyGateEmergencyHealBypass: true, PartyGateFullPartyRequired: true}
	routes := make(map[string]bool)
	seen := make(map[catalogKey]bool)
	priorityBands := make(map[string][]RotationRule)
	requiredBuffs := make(map[catalogKey]bool)
	priority := make(map[int32]uint16)
	count845 := 0
	for index, row := range rows {
		where := fmt.Sprintf("rotations[%d] route %s skill %d", index, row.RouteKey, row.SkillID)
		if !stringSet(activeRoutes...)[row.RouteKey] {
			problems.add("%s: unsupported route", where)
		}
		routes[row.RouteKey] = true
		key := catalogKey{row.RouteKey, row.SkillID}
		if seen[key] {
			problems.add("%s: duplicate route/skill", where)
		}
		seen[key] = true
		if row.MinLevel == 0 || (row.MaxLevel != 0 && row.MaxLevel < row.MinLevel) {
			problems.add("%s: invalid level band %d-%d", where, row.MinLevel, row.MaxLevel)
		}
		bandKey := fmt.Sprintf("%s/%d", row.RouteKey, row.Priority)
		priorityBands[bandKey] = append(priorityBands[bandKey], row)
		if !actions[row.Action] || !targets[row.TargetMode] || !states[row.StateGate] || !parties[row.PartyGate] {
			problems.add("%s: unknown enum value", where)
		}
		if _, ok := catalog[key]; !ok && !manualSkills[key] {
			problems.add("%s: skill is neither in route catalog nor its manuals", where)
		}
		profile, ok := profiles[row.SkillID]
		if !ok {
			problems.add("%s: missing profile", where)
		} else {
			if profile.IsAura {
				problems.add("%s: aura skills cannot appear in cast rotation", where)
			}
			if profile.SkillType == 3 {
				problems.add("%s: passive skills cannot appear in cast rotation", where)
			}
			if profile.MaxLevel == 0 {
				problems.add("%s: cast skill has zero max level", where)
			}
		}
		if row.Action == ActionSelfBuff || row.Action == ActionTeamBuff || row.Action == ActionHeal {
			requiredBuffs[key] = true
		}
		if row.SkillID == 861 {
			problems.add("%s: skill 861 belongs to state preparation, not rotation", where)
		}
		if row.SkillID == 845 {
			count845++
			if row.RouteKey != "7:2" || row.StateGate != GateLearnedAndGlobalIntervalReady || !strings.Contains(row.EffectiveCooldown, "GlobalCastInterval") {
				problems.add("%s: skill 845 must use only the global interval gate", where)
			}
		}
		if row.RouteKey == "11:2" {
			priority[row.SkillID] = row.Priority
		}
	}
	for key, bands := range priorityBands {
		for left := 0; left < len(bands); left++ {
			for right := left + 1; right < len(bands); right++ {
				if rotationBandsOverlap(bands[left], bands[right]) {
					problems.add("rotations: route/priority %s has overlapping level bands for skills %d and %d", key, bands[left].SkillID, bands[right].SkillID)
				}
			}
		}
	}
	for _, route := range activeRoutes {
		if !routes[route] {
			problems.add("rotations: missing route %s", route)
		}
	}
	if count845 != 1 {
		problems.add("rotations: skill 845 appears %d times, want once", count845)
	}
	if !(priority[211] < priority[210] && priority[210] < priority[208] && priority[208] < priority[205]) {
		problems.add("rotations: Kiếm Minh order must be 211 -> 210 -> 208 -> 205")
	}
	for _, curve := range curves {
		if curve.SkillID == 845 && len(curve.Cooldown) != 0 {
			problems.add("rotations: skill 845 curve unexpectedly has a private cooldown")
		}
	}
	return requiredBuffs
}

func rotationBandsOverlap(left, right RotationRule) bool {
	leftMax := left.MaxLevel
	if leftMax == 0 {
		leftMax = ^uint8(0)
	}
	rightMax := right.MaxLevel
	if rightMax == 0 {
		rightMax = ^uint8(0)
	}
	return left.MinLevel <= rightMax && right.MinLevel <= leftMax
}

func validateBuffs(rows []BuffRule, catalog map[catalogKey]RouteSkill, manualSkills map[catalogKey]bool, profiles map[int32]SkillProfile, required map[catalogKey]bool, problems *validationErrors) {
	if len(rows) != 27 {
		problems.add("buff matrix: got %d rows, want 27", len(rows))
	}
	kinds := map[BuffKind]bool{BuffAura: true, BuffHeal: true, BuffSelf: true, BuffTeam: true}
	seen := make(map[catalogKey]bool)
	team := make(map[int32]bool)
	count861 := 0
	for index, row := range rows {
		where := fmt.Sprintf("buffs[%d] route %s skill %d", index, row.RouteKey, row.SkillID)
		key := catalogKey{row.RouteKey, row.SkillID}
		if seen[key] {
			problems.add("%s: duplicate route/skill", where)
		}
		seen[key] = true
		if !kinds[row.Kind] {
			problems.add("%s: unknown kind %q", where, row.Kind)
		}
		if _, ok := catalog[key]; !ok && !manualSkills[key] {
			problems.add("%s: skill is neither in route catalog nor its manuals", where)
		}
		profile, ok := profiles[row.SkillID]
		if !ok {
			problems.add("%s: missing profile", where)
		} else if profile.MaxLevel == 0 {
			problems.add("%s: cast/select skill has zero max level", where)
		}
		switch row.Kind {
		case BuffAura:
			if !ok || !profile.IsAura || row.FullPartyGate || !strings.Contains(strings.ToLower(row.Activation), "revive") || row.DeathPolicy != DeathAuraReselectAfterStableRevive {
				problems.add("%s: aura requires an aura profile, no party gate, revive activation, and aura death policy", where)
			}
		case BuffTeam:
			team[row.SkillID] = true
			if !row.FullPartyGate {
				problems.add("%s: team buffs require the full-party gate", where)
			}
		case BuffSelf, BuffHeal:
			if row.FullPartyGate {
				problems.add("%s: self buffs and heals cannot require a full-party gate", where)
			}
		}
		if row.Kind == BuffHeal {
			if len(row.EffectSkillIDs) != 0 || row.DeathPolicy != DeathHealWhenNeeded {
				problems.add("%s: heal must use need-based policy without persistent effect IDs", where)
			}
		} else {
			if len(row.EffectSkillIDs) == 0 {
				problems.add("%s: persistent buff/aura requires effect skill IDs", where)
			}
			effectPersists := false
			for _, effectID := range row.EffectSkillIDs {
				effect, exists := profiles[effectID]
				if !exists {
					problems.add("%s: effect skill %d has no profile", where, effectID)
					continue
				}
				effectPersists = effectPersists || effect.NoClearOnDeath
			}
			wantEffect := row.SkillID
			if ok && profile.StartSkillID != 0 {
				wantEffect = profile.StartSkillID
			}
			if !containsSkillID(row.EffectSkillIDs, wantEffect) {
				problems.add("%s: effects do not contain source-derived skill %d", where, wantEffect)
			}
			if row.Kind != BuffAura {
				wantPolicy := DeathReapplyIfStateAbsent
				if effectPersists {
					wantPolicy = DeathPreserveIfUnknown
				}
				if row.DeathPolicy != wantPolicy {
					problems.add("%s: death policy %q, want %q", where, row.DeathPolicy, wantPolicy)
				}
			}
		}
		if row.SkillID == 861 {
			count861++
		}
	}
	for key := range required {
		if !seen[key] {
			problems.add("buff matrix: rotation route %s skill %d has no state policy", key.route, key.skill)
		}
	}
	if len(team) != 3 || !team[46] || !team[180] || !team[177] {
		problems.add("buff matrix: team buffs must be exactly skills 46, 180, and 177")
	}
	if count861 != 1 {
		problems.add("buff matrix: skill 861 appears %d times, want once", count861)
	}
}

func containsSkillID(values []int32, wanted int32) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func validateFormations(rows []FormationRule, problems *validationErrors) {
	if len(rows) != 1 {
		problems.add("formations: got %d rows, want 1", len(rows))
		return
	}
	row := rows[0]
	if row.TriggerLevel != 70 || row.ResourceTemplate != "18/1/205/1" || row.ResourceTarget != 600 || row.BookTemplate != "18/1/320/1" || row.ResultTemplate != "1/15/7/1" || row.EquipSlot != 13 {
		problems.add("formations: canonical ensure-to-target workflow does not match verified source")
	}
}

func validateMantles(rows []MantleMapping, problems *validationErrors) {
	if len(rows) != 7 {
		problems.add("mantles: got %d rows, want 7", len(rows))
	}
	byID := make(map[uint16]MantleMapping, len(rows))
	for _, row := range rows {
		if _, exists := byID[row.ResourceID]; exists {
			problems.add("mantles: duplicate resource %d", row.ResourceID)
		}
		byID[row.ResourceID] = row
	}
	for id := uint16(1); id <= 5; id++ {
		row, ok := byID[id]
		wantMin := uint8((id-1)*2 + 1)
		if !ok || row.Status != MantleVerifiedLevelBand || row.MantleRank != uint8(id) || row.MinItemLevel != wantMin || row.MaxItemLevel != wantMin+1 {
			problems.add("mantles: resource %d must be verified rank %d level band %d-%d", id, id, wantMin, wantMin+1)
		}
	}
	for _, id := range []uint16{7, 12} {
		row, ok := byID[id]
		if !ok || row.Status != MantleAmbiguous || row.MantleRank != 0 {
			problems.add("mantles: resource %d must remain ambiguous with unknown rank", id)
		}
	}
}

func stringSet(values ...string) map[string]bool {
	result := make(map[string]bool, len(values))
	for _, value := range values {
		result[value] = true
	}
	return result
}
