// Command combatcostgen derives bounded GS work estimates from the exact
// skill.txt and missile.txt tables used by the deployed GameServer.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"flag"
	"fmt"
	"go/format"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	gsFramesPerSecond        = uint64(18)
	maxScheduleUnits         = uint64(16)
	perSkillWorkRate         = uint64(18)
	maximumEstimate          = uint64(1 << 48)
	maximumMinInterval       = uint64(30_000)
	chainLightningMaxTargets = uint64(9)
)

type skillRow struct {
	id, skillType, form             int
	childID, childNum               int
	isMissile                       bool
	startID, flyID, flyEvery        int
	collideID, vanishedID, eventLvl int
}

type missileRow struct {
	id, life, collideRange, damageRange int
	repeat, damageInterval              int
}

type estimate struct {
	frames   uint64
	missiles uint64
}

type profile struct {
	skillID       int
	workUnits     uint64
	scheduleUnits uint64
	missiles      uint64
	minIntervalMS uint64
}

type calculator struct {
	skills   map[int]skillRow
	missiles map[int]missileRow
	cache    map[int]estimate
}

func main() {
	skillPath := flag.String("skill", "skill.txt", "path to the deployed GameServer skill.txt")
	missilePath := flag.String("missile", "missile.txt", "path to the deployed GameServer missile.txt")
	outputPath := flag.String("out", filepath.FromSlash("bot-runtime/gscombat/cost_generated.go"), "generated Go output")
	flag.Parse()
	if flag.NArg() != 0 {
		fail(fmt.Errorf("unexpected arguments: %q", flag.Args()))
	}

	skillBytes, skillHash, err := readSource(*skillPath)
	if err != nil {
		fail(err)
	}
	missileBytes, missileHash, err := readSource(*missilePath)
	if err != nil {
		fail(err)
	}
	skills, err := parseSkills(skillBytes)
	if err != nil {
		fail(fmt.Errorf("parse skill table: %w", err))
	}
	missiles, err := parseMissiles(missileBytes)
	if err != nil {
		fail(fmt.Errorf("parse missile table: %w", err))
	}

	calc := calculator{skills: skills, missiles: missiles, cache: make(map[int]estimate, len(skills))}
	ids := make([]int, 0, len(skills))
	for id := range skills {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	profiles := make([]profile, 0, len(ids))
	for _, id := range ids {
		estimate := calc.skill(id, make(map[int]bool), 0)
		item := buildProfile(id, estimate)
		if item.workUnits > 1 || item.minIntervalMS > 0 {
			profiles = append(profiles, item)
		}
	}

	generated, err := render(profiles, skillHash, missileHash)
	if err != nil {
		fail(err)
	}
	if err := writeAtomic(*outputPath, generated); err != nil {
		fail(err)
	}
	fmt.Printf("COMBATCOSTGEN_OK skills=%d missiles=%d profiles=%d skill_sha256=%s missile_sha256=%s output=%q\n",
		len(skills), len(missiles), len(profiles), skillHash, missileHash, *outputPath)
}

func readSource(path string) ([]byte, string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	digest := sha256.Sum256(content)
	return content, hex.EncodeToString(digest[:]), nil
}

func parseSkills(content []byte) (map[int]skillRow, error) {
	rows, err := readTSV(content)
	if err != nil {
		return nil, err
	}
	result := make(map[int]skillRow, len(rows))
	for _, row := range rows {
		id := integer(row, "SkillId")
		if id <= 0 {
			continue
		}
		result[id] = skillRow{
			id: id, skillType: integer(row, "SkillType"), form: integer(row, "SkillForm"),
			childID: integer(row, "ChildSkillId"), childNum: integer(row, "ChildSkillNum"),
			isMissile: integer(row, "IsMissileSkill") != 0,
			startID:   integer(row, "StartSkillId"), flyID: integer(row, "FlySkillId"),
			flyEvery: integer(row, "FlyEventTime"), collideID: integer(row, "CollidSkillId"),
			vanishedID: integer(row, "VanishedSkillId"), eventLvl: integer(row, "EventSkillLevel"),
		}
	}
	return result, nil
}

func parseMissiles(content []byte) (map[int]missileRow, error) {
	rows, err := readTSV(content)
	if err != nil {
		return nil, err
	}
	result := make(map[int]missileRow, len(rows))
	for _, row := range rows {
		id := integer(row, "MissileId")
		if id <= 0 {
			continue
		}
		result[id] = missileRow{
			id: id, life: integer(row, "LifeTime"), collideRange: integer(row, "CollidRange"),
			damageRange: integer(row, "DmgRange"), repeat: integer(row, "CanRepeatDamage"),
			damageInterval: integer(row, "DmgInterval"),
		}
	}
	return result, nil
}

func readTSV(content []byte) ([]map[string]string, error) {
	content = bytes.TrimPrefix(content, []byte{0xef, 0xbb, 0xbf})
	reader := csv.NewReader(bytes.NewReader(content))
	reader.Comma = '\t'
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		return nil, err
	}
	for index := range header {
		header[index] = strings.TrimSpace(header[index])
	}
	var result []map[string]string
	for line := 2; ; line++ {
		record, readErr := reader.Read()
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, fmt.Errorf("line %d: %w", line, readErr)
		}
		row := make(map[string]string, len(header))
		for index, name := range header {
			if index < len(record) {
				row[name] = strings.TrimSpace(record[index])
			}
		}
		result = append(result, row)
	}
	return result, nil
}

func integer(row map[string]string, name string) int {
	value, _ := strconv.Atoi(strings.TrimSpace(row[name]))
	return value
}

func (calc *calculator) skill(id int, visiting map[int]bool, depth int) estimate {
	if cached, exists := calc.cache[id]; exists {
		return cached
	}
	if depth >= 12 || visiting[id] {
		return estimate{frames: gsFramesPerSecond}
	}
	row, exists := calc.skills[id]
	if !exists {
		return estimate{frames: gsFramesPerSecond}
	}
	visiting[id] = true
	defer delete(visiting, id)

	result := estimate{frames: gsFramesPerSecond}
	count := expandedCount(row.form, row.childNum)
	switch row.skillType {
	case 1: // Melee actions eventually cast their configured child skill.
		if row.childID > 0 {
			result.addScaled(calc.skill(row.childID, visiting, depth+1), atLeastOne(row.childNum))
		}
	case 4: // Instant missile performs one collision and vanishes in the same call.
		result.add(calc.directMissiles(row, 1, true, visiting, depth))
	case 5:
		if row.isMissile {
			result.add(calc.directMissiles(row, count, false, visiting, depth))
		} else if row.childID > 0 {
			result.addScaled(calc.skill(row.childID, visiting, depth+1), count)
		}
	case 6: // Native lightning-chain always creates exactly one child missile.
		result.add(calc.chainLightning(row, visiting, depth))
	}
	if row.startID > 0 && eventSkillEnabled(row.eventLvl) {
		result.add(calc.skill(row.startID, visiting, depth+1))
	}
	calc.cache[id] = result
	return result
}

func (calc *calculator) chainLightning(row skillRow, visiting map[int]bool, depth int) estimate {
	result := calc.directMissiles(row, 1, false, visiting, depth)
	if row.childID <= 0 {
		return result
	}

	// Native stores ten chain entries, but the first is the launcher. Each of
	// the remaining nine entries can perform its own hit work. Building the
	// chain also repeatedly scans the nearby candidate list; areaFactor is the
	// same bounded density proxy used for missile collision searches.
	additionalTargets := chainLightningMaxTargets - 1
	result.frames = saturatingAdd(result.frames,
		saturatingMul(additionalTargets, gsFramesPerSecond))
	if template, exists := calc.missiles[row.childID]; exists {
		result.frames = saturatingAdd(result.frames,
			saturatingMul(chainLightningMaxTargets, uint64(missileAreaFactor(template))))
	}
	return result
}

func (calc *calculator) directMissiles(row skillRow, count int, instant bool,
	visiting map[int]bool, depth int) estimate {
	if count <= 0 || row.childID <= 0 {
		return estimate{}
	}
	template, exists := calc.missiles[row.childID]
	if !exists {
		return estimate{frames: saturatingMul(uint64(count), gsFramesPerSecond), missiles: uint64(count)}
	}
	life := atLeastOne(template.life)
	if instant {
		life = 1
	}
	areaFactor := missileAreaFactor(template)
	repeats := 1
	if template.repeat != 0 && template.damageInterval > 0 {
		repeats += max(0, life-1) / template.damageInterval
		if repeats > 16 {
			repeats = 16
		}
	}
	result := estimate{
		frames:   saturatingProduct(uint64(count), uint64(life), uint64(areaFactor), uint64(repeats)),
		missiles: uint64(count),
	}
	if !eventSkillEnabled(row.eventLvl) {
		return result
	}
	if row.flyID > 0 && row.flyEvery > 0 && !instant {
		flyCount := (life + row.flyEvery - 1) / row.flyEvery
		result.addScaled(calc.skill(row.flyID, visiting, depth+1), count*flyCount)
	}
	if row.collideID > 0 {
		result.addScaled(calc.skill(row.collideID, visiting, depth+1), count*repeats)
	}
	if row.vanishedID > 0 {
		result.addScaled(calc.skill(row.vanishedID, visiting, depth+1), count)
	}
	return result
}

func missileAreaFactor(template missileRow) int {
	radius := template.collideRange
	if template.damageRange > radius {
		radius = template.damageRange
	}
	areaFactor := 1 + max(0, radius-1)/8
	if areaFactor > 8 {
		return 8
	}
	return areaFactor
}

func expandedCount(form, configured int) int {
	configured = atLeastOne(configured)
	switch form {
	case 5: // emKSKILL_MF_ZONESQUARE
		return boundedIntProduct(configured, configured)
	case 6: // emKSKILL_MF_ZONEROUND: mirror KSkillCast::__CastRound.
		radius := configured / 2
		radiusSquared := float64(configured*configured) / 4
		count := 0
		for y := -radius; y <= radius; y++ {
			x := int(math.Sqrt(maxFloat(0, radiusSquared-float64(y*y))))
			count += x*2 + 1
		}
		return atLeastOne(count)
	default:
		return configured
	}
}

func buildProfile(skillID int, value estimate) profile {
	extraFrames := uint64(0)
	if value.frames > gsFramesPerSecond {
		extraFrames = value.frames - gsFramesPerSecond
	}
	// Runtime enchant additions are not present in the static tables. Keep 25%
	// headroom on missile/event work while retaining a one-unit base cast.
	weightedExtra := saturatingMul(extraFrames, 5)
	weightedExtra = (weightedExtra + 3) / 4
	workUnits := uint64(1)
	if weightedExtra > 0 {
		workUnits += (weightedExtra + gsFramesPerSecond - 1) / gsFramesPerSecond
	}
	scheduleUnits := workUnits
	if scheduleUnits > maxScheduleUnits {
		scheduleUnits = maxScheduleUnits
	}
	minInterval := uint64(0)
	if workUnits > maxScheduleUnits {
		minInterval = (workUnits*1000 + perSkillWorkRate - 1) / perSkillWorkRate
		if minInterval > maximumMinInterval {
			minInterval = maximumMinInterval
		}
	}
	return profile{
		skillID: skillID, workUnits: workUnits, scheduleUnits: scheduleUnits,
		missiles: value.missiles, minIntervalMS: minInterval,
	}
}

func render(profiles []profile, skillHash, missileHash string) ([]byte, error) {
	var output bytes.Buffer
	fmt.Fprintln(&output, "// Code generated by combatcostgen; DO NOT EDIT.")
	fmt.Fprintln(&output, "package gscombat")
	fmt.Fprintln(&output)
	fmt.Fprintf(&output, "const CombatCostSkillSourceSHA256 = %q\n", skillHash)
	fmt.Fprintf(&output, "const CombatCostMissileSourceSHA256 = %q\n", missileHash)
	fmt.Fprintln(&output)
	fmt.Fprintln(&output, "var generatedCombatCosts = []CombatCostProfile{")
	for _, item := range profiles {
		fmt.Fprintf(&output, "{SkillID: %d, WorkUnits: %d, ScheduleUnits: %d, MissileCount: %d, MinIntervalMS: %d},\n",
			item.skillID, item.workUnits, item.scheduleUnits, item.missiles, item.minIntervalMS)
	}
	fmt.Fprintln(&output, "}")
	return format.Source(output.Bytes())
}

func writeAtomic(path string, content []byte) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(absolute), ".combat-cost-*.tmp")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if _, err := temporary.Write(content); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, absolute)
}

func (value *estimate) add(other estimate) {
	value.frames = saturatingAdd(value.frames, other.frames)
	value.missiles = saturatingAdd(value.missiles, other.missiles)
}

func (value *estimate) addScaled(other estimate, scale int) {
	if scale <= 0 {
		return
	}
	value.frames = saturatingAdd(value.frames, saturatingMul(other.frames, uint64(scale)))
	value.missiles = saturatingAdd(value.missiles, saturatingMul(other.missiles, uint64(scale)))
}

func saturatingProduct(values ...uint64) uint64 {
	result := uint64(1)
	for _, value := range values {
		result = saturatingMul(result, value)
	}
	return result
}

func saturatingMul(left, right uint64) uint64 {
	if left == 0 || right == 0 {
		return 0
	}
	if left > maximumEstimate/right {
		return maximumEstimate
	}
	return left * right
}

func saturatingAdd(left, right uint64) uint64 {
	if left >= maximumEstimate-right {
		return maximumEstimate
	}
	return left + right
}

func atLeastOne(value int) int {
	if value < 1 {
		return 1
	}
	return value
}

// Native GetEventSkillLevel maps -1 to the caster's current skill level.
// Zero disables event skills; other negative values remain invalid.
func eventSkillEnabled(level int) bool {
	return level == -1 || level > 0
}

func boundedIntProduct(left, right int) int {
	value := int64(left) * int64(right)
	if value > 4096 {
		return 4096
	}
	return int(value)
}

func maxFloat(left, right float64) float64 {
	if left > right {
		return left
	}
	return right
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "COMBATCOSTGEN_ERROR:", err)
	os.Exit(1)
}
