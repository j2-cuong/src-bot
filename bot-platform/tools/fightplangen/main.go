// Command fightplangen validates the canonical Phase 6 CSV files and freezes
// them into the gsfightplan package.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"kiemthe/bot-platform/bot-runtime/gsfightplan"
)

var sourceNames = []string{
	"buff-aura-matrix.csv",
	"formations.csv",
	"manuals.csv",
	"phi-phong-res.csv",
	"rotations.csv",
	"skill-builds.csv",
	"skill-catalog-supplement.csv",
	"skill-catalog.csv",
	"skill-curves.csv",
	"skill-profiles.csv",
}

type sourceSet struct {
	files  map[string][]byte
	digest string
}

type csvRow struct {
	file   string
	line   int
	values map[string]string
}

type rowDecoder struct {
	row csvRow
	err error
}

type catalogProfile struct {
	route       gsfightplan.RouteSkill
	profile     gsfightplan.SkillProfile
	sourceValid bool
}

func main() {
	dataDir := flag.String("data", filepath.FromSlash("../docs/phase6/data"), "directory containing canonical Phase 6 CSV files")
	output := flag.String("out", filepath.FromSlash("bot-runtime/gsfightplan/data_generated.go"), "generated Go source file")
	flag.Parse()
	if flag.NArg() != 0 {
		fail("arguments", fmt.Errorf("unexpected positional arguments: %q", flag.Args()))
	}

	sources, err := readSources(*dataDir)
	if err != nil {
		fail("read_sources", err)
	}
	data, err := parseData(sources)
	if err != nil {
		fail("parse_sources", err)
	}
	if err := gsfightplan.Validate(data); err != nil {
		fail("validate", err)
	}
	generated, err := render(data)
	if err != nil {
		fail("render", err)
	}
	if err := writeAtomic(*output, generated); err != nil {
		fail("write", err)
	}
	fmt.Printf("FIGHTPLANGEN_OK profiles=%d catalog=%d unsupported=%d builds=%d curves=%d rotations=%d buffs=%d manuals=%d formations=%d mantles=%d sha256=%s output=%q\n",
		len(data.Profiles), len(data.Catalog), len(data.UnsupportedCatalog), len(data.Builds), len(data.Curves), len(data.Rotations), len(data.Buffs), len(data.Manuals), len(data.Formations), len(data.Mantles), data.SourceSHA256, *output)
}

func readSources(directory string) (sourceSet, error) {
	abs, err := filepath.Abs(directory)
	if err != nil {
		return sourceSet{}, err
	}
	names := append([]string(nil), sourceNames...)
	sort.Strings(names)
	files := make(map[string][]byte, len(names))
	hash := sha256.New()
	for _, name := range names {
		content, err := os.ReadFile(filepath.Join(abs, name))
		if err != nil {
			return sourceSet{}, fmt.Errorf("read %s: %w", name, err)
		}
		if !utf8.Valid(content) {
			return sourceSet{}, fmt.Errorf("%s is not valid UTF-8", name)
		}
		files[name] = content
		writeHashPart(hash, []byte(name))
		writeHashPart(hash, content)
	}
	return sourceSet{files: files, digest: hex.EncodeToString(hash.Sum(nil))}, nil
}

func writeHashPart(hash io.Writer, value []byte) {
	var length [8]byte
	for index := range length {
		length[len(length)-1-index] = byte(uint64(len(value)) >> (index * 8))
	}
	_, _ = hash.Write(length[:])
	_, _ = hash.Write(value)
}

func parseData(sources sourceSet) (gsfightplan.Data, error) {
	profiles, err := parseProfiles(sources.files["skill-profiles.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	catalog, embeddedCatalog, err := parseCatalog("skill-catalog.csv", sources.files["skill-catalog.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	unsupported, embeddedUnsupported, err := parseCatalog("skill-catalog-supplement.csv", sources.files["skill-catalog-supplement.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	if err := compareCatalogProfiles(profiles, append(embeddedCatalog, embeddedUnsupported...)); err != nil {
		return gsfightplan.Data{}, err
	}
	builds, err := parseBuilds(sources.files["skill-builds.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	curves, err := parseCurves(sources.files["skill-curves.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	rotations, err := parseRotations(sources.files["rotations.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	buffs, err := parseBuffs(sources.files["buff-aura-matrix.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	manuals, err := parseManuals(sources.files["manuals.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	formations, err := parseFormations(sources.files["formations.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	mantles, err := parseMantles(sources.files["phi-phong-res.csv"])
	if err != nil {
		return gsfightplan.Data{}, err
	}
	return gsfightplan.Data{
		SchemaVersion:      gsfightplan.SchemaVersion,
		SourceSHA256:       sources.digest,
		Profiles:           profiles,
		Catalog:            catalog,
		UnsupportedCatalog: unsupported,
		Builds:             builds,
		Curves:             curves,
		Rotations:          rotations,
		Buffs:              buffs,
		Manuals:            manuals,
		Formations:         formations,
		Mantles:            mantles,
	}, nil
}

func readRows(file string, content []byte, header []string) ([]csvRow, error) {
	content = bytes.TrimPrefix(content, []byte{0xef, 0xbb, 0xbf})
	reader := csv.NewReader(bytes.NewReader(content))
	reader.FieldsPerRecord = len(header)
	actualHeader, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("%s: read header: %w", file, err)
	}
	if !reflect.DeepEqual(actualHeader, header) {
		return nil, fmt.Errorf("%s: header mismatch\n got: %s\nwant: %s", file, strings.Join(actualHeader, ","), strings.Join(header, ","))
	}
	var rows []csvRow
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		line, _ := reader.FieldPos(0)
		values := make(map[string]string, len(header))
		for index, name := range header {
			values[name] = record[index]
		}
		rows = append(rows, csvRow{file: file, line: line, values: values})
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("%s: no data rows", file)
	}
	return rows, nil
}

func (d *rowDecoder) raw(name string, optional bool) string {
	if d.err != nil {
		return ""
	}
	value, ok := d.row.values[name]
	if !ok {
		d.err = d.fieldError(name, "column was not decoded")
		return ""
	}
	if value != strings.TrimSpace(value) {
		d.err = d.fieldError(name, "leading or trailing whitespace is not allowed")
		return ""
	}
	if value == "" && !optional {
		d.err = d.fieldError(name, "value is required")
	}
	return value
}

func (d *rowDecoder) string(name string) string {
	return d.raw(name, false)
}

func (d *rowDecoder) optionalString(name string) string {
	return d.raw(name, true)
}

func (d *rowDecoder) boolean(name string, optional bool) bool {
	value := d.raw(name, optional)
	if d.err != nil || value == "" {
		return false
	}
	switch value {
	case "1", "true", "True":
		return true
	case "0", "false", "False":
		return false
	default:
		d.err = d.fieldError(name, fmt.Sprintf("invalid boolean %q", value))
		return false
	}
}

func (d *rowDecoder) int(name string, bits int, optional bool) int64 {
	value := d.raw(name, optional)
	if d.err != nil || value == "" {
		return 0
	}
	parsed, err := strconv.ParseInt(value, 10, bits)
	if err != nil {
		d.err = d.fieldError(name, fmt.Sprintf("invalid signed integer %q: %v", value, err))
		return 0
	}
	return parsed
}

func (d *rowDecoder) uint(name string, bits int, optional bool) uint64 {
	value := d.raw(name, optional)
	if d.err != nil || value == "" {
		return 0
	}
	parsed, err := strconv.ParseUint(value, 10, bits)
	if err != nil {
		d.err = d.fieldError(name, fmt.Sprintf("invalid unsigned integer %q: %v", value, err))
		return 0
	}
	return parsed
}

func (d *rowDecoder) int32(name string, optional bool) int32 {
	return int32(d.int(name, 32, optional))
}

func (d *rowDecoder) int16(name string, optional bool) int16 {
	return int16(d.int(name, 16, optional))
}

func (d *rowDecoder) uint16(name string, optional bool) uint16 {
	return uint16(d.uint(name, 16, optional))
}

func (d *rowDecoder) uint8(name string, optional bool) uint8 {
	return uint8(d.uint(name, 8, optional))
}

func (d *rowDecoder) int32List(name string, optional bool) []int32 {
	value := d.raw(name, optional)
	if d.err != nil || value == "" {
		return nil
	}
	parts := strings.Split(value, ";")
	result := make([]int32, 0, len(parts))
	for _, part := range parts {
		if part == "" || part != strings.TrimSpace(part) {
			d.err = d.fieldError(name, fmt.Sprintf("invalid semicolon list %q", value))
			return nil
		}
		parsed, err := strconv.ParseInt(part, 10, 32)
		if err != nil {
			d.err = d.fieldError(name, fmt.Sprintf("invalid skill ID %q: %v", part, err))
			return nil
		}
		result = append(result, int32(parsed))
	}
	return result
}

func (d *rowDecoder) curve(name string) []gsfightplan.CurvePoint {
	value := d.raw(name, true)
	if d.err != nil || value == "" {
		return nil
	}
	parts := strings.Split(value, ";")
	points := make([]gsfightplan.CurvePoint, 0, len(parts))
	for _, part := range parts {
		fields := strings.Split(part, ":")
		if len(fields) != 2 || fields[0] == "" || fields[1] == "" || part != strings.TrimSpace(part) {
			d.err = d.fieldError(name, fmt.Sprintf("invalid curve point %q", part))
			return nil
		}
		level, err := strconv.ParseUint(fields[0], 10, 8)
		if err != nil {
			d.err = d.fieldError(name, fmt.Sprintf("invalid curve level %q: %v", fields[0], err))
			return nil
		}
		value, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			d.err = d.fieldError(name, fmt.Sprintf("invalid curve value %q: %v", fields[1], err))
			return nil
		}
		points = append(points, gsfightplan.CurvePoint{Level: uint8(level), Value: value})
	}
	return points
}

func (d *rowDecoder) fieldError(name, detail string) error {
	return fmt.Errorf("%s:%d field %q: %s", d.row.file, d.row.line, name, detail)
}

var profileHeader = []string{
	"skill_id", "skill_name", "class_name", "skill_type", "skill_kind", "skill_style", "relation",
	"is_damage", "is_aura", "is_melee", "target_only", "attack_radius_mps", "ignore_distance",
	"skill_cost_type", "cost_value", "base_time_per_cast_frames", "base_time_per_cast_horse_frames",
	"state_time", "no_clear_on_death", "start_skill_id", "is_exp_skill", "faction_limit", "route_limit",
	"weapon_limit", "horse_limit", "peace_can_use", "req_level", "max_level",
}

var catalogHeader = []string{
	"route_key", "faction_id", "faction_name", "route_id", "route_name", "slot", "skill_id", "skill_name",
	"source_valid", "req_level", "max_level", "skill_type", "skill_kind", "skill_style", "relation",
	"is_damage", "is_aura", "is_melee", "target_only", "attack_radius_mps", "ignore_distance",
	"skill_cost_type", "cost_value", "base_time_per_cast_frames", "base_time_per_cast_horse_frames",
	"state_time", "no_clear_on_death", "start_skill_id", "is_exp_skill", "faction_limit", "route_limit",
	"weapon_limit", "horse_limit", "peace_can_use", "class_name",
}

func parseProfiles(content []byte) ([]gsfightplan.SkillProfile, error) {
	rows, err := readRows("skill-profiles.csv", content, profileHeader)
	if err != nil {
		return nil, err
	}
	result := make([]gsfightplan.SkillProfile, 0, len(rows))
	for _, row := range rows {
		decoder := rowDecoder{row: row}
		profile := parseProfile(&decoder, true)
		if decoder.err != nil {
			return nil, decoder.err
		}
		result = append(result, profile)
	}
	return result, nil
}

func parseProfile(decoder *rowDecoder, requireCore bool) gsfightplan.SkillProfile {
	name := decoder.optionalString("skill_name")
	className := decoder.optionalString("class_name")
	if requireCore {
		if name == "" && decoder.err == nil {
			decoder.err = decoder.fieldError("skill_name", "value is required")
		}
		if className == "" && decoder.err == nil {
			decoder.err = decoder.fieldError("class_name", "value is required")
		}
	}
	return gsfightplan.SkillProfile{
		ID:                         decoder.int32("skill_id", false),
		Name:                       name,
		ClassName:                  className,
		SkillType:                  decoder.uint8("skill_type", true),
		SkillKind:                  decoder.int16("skill_kind", true),
		SkillStyle:                 decoder.optionalString("skill_style"),
		Relation:                   decoder.optionalString("relation"),
		IsDamage:                   decoder.boolean("is_damage", false),
		IsAura:                     decoder.boolean("is_aura", false),
		IsMelee:                    decoder.boolean("is_melee", false),
		TargetOnly:                 decoder.boolean("target_only", false),
		AttackRadiusMPS:            decoder.int32("attack_radius_mps", false),
		IgnoreDistance:             decoder.boolean("ignore_distance", false),
		SkillCostType:              decoder.optionalString("skill_cost_type"),
		CostValue:                  decoder.int32("cost_value", true),
		BaseTimePerCastFrames:      decoder.int32("base_time_per_cast_frames", true),
		BaseTimePerCastHorseFrames: decoder.int32("base_time_per_cast_horse_frames", true),
		StateTime:                  decoder.int32("state_time", true),
		NoClearOnDeath:             decoder.boolean("no_clear_on_death", true),
		StartSkillID:               decoder.int32("start_skill_id", true),
		IsExpSkill:                 decoder.boolean("is_exp_skill", false),
		FactionLimit:               decoder.uint8("faction_limit", true),
		RouteLimit:                 decoder.uint8("route_limit", true),
		WeaponLimit:                decoder.int16("weapon_limit", true),
		HorseLimit:                 decoder.int16("horse_limit", true),
		PeaceCanUse:                decoder.boolean("peace_can_use", false),
		ReqLevel:                   decoder.uint8("req_level", true),
		MaxLevel:                   decoder.uint8("max_level", true),
	}
}

func parseCatalog(file string, content []byte) ([]gsfightplan.RouteSkill, []catalogProfile, error) {
	rows, err := readRows(file, content, catalogHeader)
	if err != nil {
		return nil, nil, err
	}
	routes := make([]gsfightplan.RouteSkill, 0, len(rows))
	embedded := make([]catalogProfile, 0, len(rows))
	for _, row := range rows {
		decoder := rowDecoder{row: row}
		route := gsfightplan.RouteSkill{
			RouteKey:    decoder.string("route_key"),
			FactionID:   decoder.uint8("faction_id", false),
			FactionName: decoder.string("faction_name"),
			RouteID:     decoder.uint8("route_id", false),
			RouteName:   decoder.string("route_name"),
			Slot:        decoder.uint8("slot", false),
			SkillID:     decoder.int32("skill_id", false),
			SkillName:   decoder.string("skill_name"),
			SourceValid: decoder.boolean("source_valid", false),
			ReqLevel:    decoder.uint8("req_level", true),
			MaxLevel:    decoder.uint8("max_level", true),
		}
		profile := gsfightplan.SkillProfile{
			ID:                         route.SkillID,
			Name:                       route.SkillName,
			ClassName:                  decoder.optionalString("class_name"),
			SkillType:                  decoder.uint8("skill_type", true),
			SkillKind:                  decoder.int16("skill_kind", true),
			SkillStyle:                 decoder.optionalString("skill_style"),
			Relation:                   decoder.optionalString("relation"),
			IsDamage:                   decoder.boolean("is_damage", true),
			IsAura:                     decoder.boolean("is_aura", true),
			IsMelee:                    decoder.boolean("is_melee", true),
			TargetOnly:                 decoder.boolean("target_only", true),
			AttackRadiusMPS:            decoder.int32("attack_radius_mps", true),
			IgnoreDistance:             decoder.boolean("ignore_distance", true),
			SkillCostType:              decoder.optionalString("skill_cost_type"),
			CostValue:                  decoder.int32("cost_value", true),
			BaseTimePerCastFrames:      decoder.int32("base_time_per_cast_frames", true),
			BaseTimePerCastHorseFrames: decoder.int32("base_time_per_cast_horse_frames", true),
			StateTime:                  decoder.int32("state_time", true),
			NoClearOnDeath:             decoder.boolean("no_clear_on_death", true),
			StartSkillID:               decoder.int32("start_skill_id", true),
			IsExpSkill:                 decoder.boolean("is_exp_skill", true),
			FactionLimit:               decoder.uint8("faction_limit", true),
			RouteLimit:                 decoder.uint8("route_limit", true),
			WeaponLimit:                decoder.int16("weapon_limit", true),
			HorseLimit:                 decoder.int16("horse_limit", true),
			PeaceCanUse:                decoder.boolean("peace_can_use", true),
			ReqLevel:                   route.ReqLevel,
			MaxLevel:                   route.MaxLevel,
		}
		if decoder.err != nil {
			return nil, nil, decoder.err
		}
		routes = append(routes, route)
		embedded = append(embedded, catalogProfile{route: route, profile: profile, sourceValid: route.SourceValid})
	}
	return routes, embedded, nil
}

func compareCatalogProfiles(profiles []gsfightplan.SkillProfile, catalog []catalogProfile) error {
	byID := make(map[int32]gsfightplan.SkillProfile, len(profiles))
	for _, profile := range profiles {
		byID[profile.ID] = profile
	}
	for _, row := range catalog {
		if !row.sourceValid {
			zero := gsfightplan.SkillProfile{ID: row.route.SkillID, Name: row.route.SkillName}
			if row.profile != zero {
				return fmt.Errorf("catalog route %s skill %d: invalid source row must have zero/empty source profile fields", row.route.RouteKey, row.route.SkillID)
			}
			continue
		}
		profile, ok := byID[row.route.SkillID]
		if !ok {
			return fmt.Errorf("catalog route %s skill %d: source-valid row has no profile", row.route.RouteKey, row.route.SkillID)
		}
		if row.profile != profile {
			return fmt.Errorf("catalog route %s skill %d: embedded profile differs from skill-profiles.csv: %s", row.route.RouteKey, row.route.SkillID, firstProfileDifference(profile, row.profile))
		}
	}
	return nil
}

func firstProfileDifference(want, got gsfightplan.SkillProfile) string {
	wantValue := reflect.ValueOf(want)
	gotValue := reflect.ValueOf(got)
	typeInfo := wantValue.Type()
	for index := 0; index < wantValue.NumField(); index++ {
		if !reflect.DeepEqual(wantValue.Field(index).Interface(), gotValue.Field(index).Interface()) {
			return fmt.Sprintf("field %s got=%v want=%v", typeInfo.Field(index).Name, gotValue.Field(index).Interface(), wantValue.Field(index).Interface())
		}
	}
	return "unknown difference"
}

func parseBuilds(content []byte) ([]gsfightplan.BuildRule, error) {
	header := []string{"route_key", "faction_id", "route_id", "route_name", "skill_id", "skill_name", "req_level", "max_level", "fixed_policy", "fixed_target", "fixed_priority", "dynamic_attack_tier", "dynamic_priority", "reason"}
	rows, err := readRows("skill-builds.csv", content, header)
	if err != nil {
		return nil, err
	}
	result := make([]gsfightplan.BuildRule, 0, len(rows))
	for _, row := range rows {
		decoder := rowDecoder{row: row}
		result = append(result, gsfightplan.BuildRule{
			RouteKey:          decoder.string("route_key"),
			FactionID:         decoder.uint8("faction_id", false),
			RouteID:           decoder.uint8("route_id", false),
			RouteName:         decoder.string("route_name"),
			SkillID:           decoder.int32("skill_id", false),
			SkillName:         decoder.string("skill_name"),
			ReqLevel:          decoder.uint8("req_level", true),
			MaxLevel:          decoder.uint8("max_level", true),
			FixedPolicy:       gsfightplan.BuildPolicy(decoder.string("fixed_policy")),
			FixedTarget:       decoder.uint8("fixed_target", false),
			FixedPriority:     decoder.uint16("fixed_priority", false),
			DynamicAttackTier: decoder.boolean("dynamic_attack_tier", false),
			DynamicPriority:   decoder.uint16("dynamic_priority", true),
			Reason:            decoder.string("reason"),
		})
		if decoder.err != nil {
			return nil, decoder.err
		}
	}
	return result, nil
}

func parseCurves(content []byte) ([]gsfightplan.SkillCurve, error) {
	header := []string{"skill_id", "skill_name", "class_name", "attack_radius_effective", "cooldown_curve_s", "state_time_curve_s", "cost_curve", "base_time_per_cast_frames", "base_state_time_frames", "lua_file"}
	rows, err := readRows("skill-curves.csv", content, header)
	if err != nil {
		return nil, err
	}
	result := make([]gsfightplan.SkillCurve, 0, len(rows))
	for _, row := range rows {
		decoder := rowDecoder{row: row}
		result = append(result, gsfightplan.SkillCurve{
			SkillID:               decoder.int32("skill_id", false),
			SkillName:             decoder.string("skill_name"),
			ClassName:             decoder.string("class_name"),
			AttackRadiusEffective: decoder.int32("attack_radius_effective", false),
			Cooldown:              decoder.curve("cooldown_curve_s"),
			StateTime:             decoder.curve("state_time_curve_s"),
			Cost:                  decoder.curve("cost_curve"),
			BaseTimePerCastFrames: decoder.int32("base_time_per_cast_frames", false),
			BaseStateTimeFrames:   decoder.int32("base_state_time_frames", false),
			LuaFile:               decoder.optionalString("lua_file"),
		})
		if decoder.err != nil {
			return nil, decoder.err
		}
	}
	return result, nil
}

func parseRotations(content []byte) ([]gsfightplan.RotationRule, error) {
	header := []string{"route_key", "route_name", "priority", "min_level", "max_level", "skill_id", "skill_name", "action", "target_mode", "attack_radius_mps", "ignore_distance", "effective_cooldown", "state_gate", "party_gate", "notes"}
	rows, err := readRows("rotations.csv", content, header)
	if err != nil {
		return nil, err
	}
	result := make([]gsfightplan.RotationRule, 0, len(rows))
	for _, row := range rows {
		decoder := rowDecoder{row: row}
		result = append(result, gsfightplan.RotationRule{
			RouteKey:          decoder.string("route_key"),
			RouteName:         decoder.string("route_name"),
			Priority:          decoder.uint16("priority", false),
			MinLevel:          decoder.uint8("min_level", false),
			MaxLevel:          decoder.uint8("max_level", true),
			SkillID:           decoder.int32("skill_id", false),
			SkillName:         decoder.string("skill_name"),
			Action:            gsfightplan.Action(decoder.string("action")),
			TargetMode:        gsfightplan.TargetMode(decoder.string("target_mode")),
			AttackRadiusMPS:   decoder.int32("attack_radius_mps", false),
			IgnoreDistance:    decoder.boolean("ignore_distance", false),
			EffectiveCooldown: decoder.string("effective_cooldown"),
			StateGate:         gsfightplan.StateGate(decoder.string("state_gate")),
			PartyGate:         gsfightplan.PartyGate(decoder.string("party_gate")),
			Notes:             decoder.string("notes"),
		})
		if decoder.err != nil {
			return nil, decoder.err
		}
	}
	return result, nil
}

func parseBuffs(content []byte) ([]gsfightplan.BuffRule, error) {
	header := []string{"route_key", "route_name", "skill_id", "skill_name", "kind", "activation", "target", "full_party_gate", "state_source", "effect_skill_ids", "death_policy", "reapply_after_death", "notes"}
	rows, err := readRows("buff-aura-matrix.csv", content, header)
	if err != nil {
		return nil, err
	}
	result := make([]gsfightplan.BuffRule, 0, len(rows))
	for _, row := range rows {
		decoder := rowDecoder{row: row}
		result = append(result, gsfightplan.BuffRule{
			RouteKey:          decoder.string("route_key"),
			RouteName:         decoder.string("route_name"),
			SkillID:           decoder.int32("skill_id", false),
			SkillName:         decoder.string("skill_name"),
			Kind:              gsfightplan.BuffKind(decoder.string("kind")),
			Activation:        decoder.string("activation"),
			Target:            decoder.string("target"),
			FullPartyGate:     decoder.boolean("full_party_gate", false),
			StateSource:       decoder.string("state_source"),
			EffectSkillIDs:    decoder.int32List("effect_skill_ids", true),
			DeathPolicy:       gsfightplan.DeathPolicy(decoder.string("death_policy")),
			ReapplyAfterDeath: decoder.string("reapply_after_death"),
			Notes:             decoder.string("notes"),
		})
		if decoder.err != nil {
			return nil, decoder.err
		}
	}
	return result, nil
}

func parseManuals(content []byte) ([]gsfightplan.ManualRule, error) {
	header := []string{
		"route_key", "faction_id", "route_id", "route_name", "faction_series", "series_branch", "manual_tier",
		"player_level", "genre", "detail", "particular", "item_level", "item_name", "item_value", "granted_skill_ids",
		"source_script", "currency_template", "currency_count", "paid_required_free_bag_cells", "free_variant_script",
		"free_variant_task_3028_min", "free_variant_level_min", "free_required_free_bag_cells",
	}
	rows, err := readRows("manuals.csv", content, header)
	if err != nil {
		return nil, err
	}
	result := make([]gsfightplan.ManualRule, 0, len(rows))
	for _, row := range rows {
		decoder := rowDecoder{row: row}
		result = append(result, gsfightplan.ManualRule{
			RouteKey:                 decoder.string("route_key"),
			FactionID:                decoder.uint8("faction_id", false),
			RouteID:                  decoder.uint8("route_id", false),
			RouteName:                decoder.string("route_name"),
			FactionSeries:            decoder.uint8("faction_series", false),
			SeriesBranch:             decoder.string("series_branch"),
			ManualTier:               gsfightplan.ManualTier(decoder.string("manual_tier")),
			PlayerLevel:              decoder.uint8("player_level", false),
			Genre:                    decoder.uint8("genre", false),
			Detail:                   decoder.uint16("detail", false),
			Particular:               decoder.uint16("particular", false),
			ItemLevel:                decoder.uint8("item_level", false),
			ItemName:                 decoder.string("item_name"),
			ItemValue:                decoder.int32("item_value", false),
			GrantedSkillIDs:          decoder.int32List("granted_skill_ids", false),
			SourceScript:             decoder.string("source_script"),
			CurrencyTemplate:         decoder.optionalString("currency_template"),
			CurrencyCount:            decoder.uint16("currency_count", false),
			PaidRequiredFreeBagCells: decoder.uint8("paid_required_free_bag_cells", false),
			FreeVariantScript:        decoder.optionalString("free_variant_script"),
			FreeVariantTask3028Min:   decoder.int32("free_variant_task_3028_min", true),
			FreeVariantLevelMin:      decoder.uint8("free_variant_level_min", true),
			FreeRequiredFreeBagCells: decoder.uint8("free_required_free_bag_cells", true),
		})
		if decoder.err != nil {
			return nil, decoder.err
		}
	}
	return result, nil
}

func parseFormations(content []byte) ([]gsfightplan.FormationRule, error) {
	header := []string{"trigger_level", "resource_template", "resource_target", "book_template", "book_name", "selection_group", "selection_name", "result_template", "equip_slot", "workflow_owner", "notes"}
	rows, err := readRows("formations.csv", content, header)
	if err != nil {
		return nil, err
	}
	result := make([]gsfightplan.FormationRule, 0, len(rows))
	for _, row := range rows {
		decoder := rowDecoder{row: row}
		result = append(result, gsfightplan.FormationRule{
			TriggerLevel:     decoder.uint8("trigger_level", false),
			ResourceTemplate: decoder.string("resource_template"),
			ResourceTarget:   decoder.uint16("resource_target", false),
			BookTemplate:     decoder.string("book_template"),
			BookName:         decoder.string("book_name"),
			SelectionGroup:   decoder.string("selection_group"),
			SelectionName:    decoder.string("selection_name"),
			ResultTemplate:   decoder.string("result_template"),
			EquipSlot:        decoder.uint8("equip_slot", false),
			WorkflowOwner:    decoder.string("workflow_owner"),
			Notes:            decoder.string("notes"),
		})
		if decoder.err != nil {
			return nil, decoder.err
		}
	}
	return result, nil
}

func parseMantles(content []byte) ([]gsfightplan.MantleMapping, error) {
	header := []string{"resource_id", "mapping_status", "mantle_rank", "min_item_level", "max_item_level", "representative_name", "source_rows"}
	rows, err := readRows("phi-phong-res.csv", content, header)
	if err != nil {
		return nil, err
	}
	result := make([]gsfightplan.MantleMapping, 0, len(rows))
	for _, row := range rows {
		decoder := rowDecoder{row: row}
		result = append(result, gsfightplan.MantleMapping{
			ResourceID:         decoder.uint16("resource_id", false),
			Status:             gsfightplan.MantleMappingStatus(decoder.string("mapping_status")),
			MantleRank:         decoder.uint8("mantle_rank", true),
			MinItemLevel:       decoder.uint8("min_item_level", false),
			MaxItemLevel:       decoder.uint8("max_item_level", false),
			RepresentativeName: decoder.string("representative_name"),
			SourceRows:         decoder.uint16("source_rows", false),
		})
		if decoder.err != nil {
			return nil, decoder.err
		}
	}
	return result, nil
}

func render(data gsfightplan.Data) ([]byte, error) {
	literal := fmt.Sprintf("%#v", data)
	literal = strings.ReplaceAll(literal, "gsfightplan.", "")
	literal = expandLiteral(literal)

	var source bytes.Buffer
	fmt.Fprintln(&source, "// Code generated by tools/fightplangen; DO NOT EDIT.")
	fmt.Fprintln(&source)
	fmt.Fprintln(&source, "package gsfightplan")
	fmt.Fprintln(&source)
	fmt.Fprintln(&source, "var canonicalData = "+literal)
	fmt.Fprintln(&source)
	fmt.Fprintln(&source, "// Canonical returns the validated, immutable Phase 6 fight plan data.")
	fmt.Fprintln(&source, "func Canonical() *Data {")
	fmt.Fprintln(&source, "\treturn &canonicalData")
	fmt.Fprintln(&source, "}")

	formatted, err := format.Source(source.Bytes())
	if err != nil {
		return nil, fmt.Errorf("gofmt generated source: %w", err)
	}
	return formatted, nil
}

// expandLiteral adds stable line breaks to fmt's valid but single-line Go
// representation. format.Source performs the final canonical formatting.
func expandLiteral(literal string) string {
	var output strings.Builder
	indent := 0
	lineStart := true
	var quote byte
	escaped := false
	writeIndent := func() {
		if !lineStart {
			return
		}
		output.WriteString(strings.Repeat("\t", indent))
		lineStart = false
	}
	newline := func() {
		output.WriteByte('\n')
		lineStart = true
	}
	for index := 0; index < len(literal); index++ {
		char := literal[index]
		if quote != 0 {
			writeIndent()
			output.WriteByte(char)
			if escaped {
				escaped = false
			} else if char == '\\' && quote != '`' {
				escaped = true
			} else if char == quote {
				quote = 0
			}
			continue
		}
		switch char {
		case '"', '\'', '`':
			writeIndent()
			quote = char
			output.WriteByte(char)
		case '{':
			writeIndent()
			output.WriteByte(char)
			indent++
			newline()
		case '}':
			indent--
			if !lineStart {
				output.WriteByte(',')
				newline()
			}
			writeIndent()
			output.WriteByte(char)
		case ',':
			writeIndent()
			output.WriteByte(char)
			newline()
		default:
			if char == ' ' && lineStart {
				continue
			}
			writeIndent()
			output.WriteByte(char)
		}
	}
	return strings.TrimSpace(output.String())
}

func writeAtomic(path string, data []byte) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	directory := filepath.Dir(absolute)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".fightplangen-*.go")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	keepTemporary := true
	defer func() {
		_ = temporary.Close()
		if keepTemporary {
			_ = os.Remove(temporaryPath)
		}
	}()
	if _, err := temporary.Write(data); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, absolute); err != nil {
		return err
	}
	keepTemporary = false
	return nil
}

func fail(stage string, err error) {
	fmt.Fprintf(os.Stderr, "FIGHTPLANGEN_ERROR stage=%s error=%q\n", stage, err)
	os.Exit(1)
}
