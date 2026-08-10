package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"kiemthe/bot-platform/bot-runtime/gscombat"
)

func verifyCombatCostSources() error {
	const relativeSkill = "setting/fightskill/skill.txt"
	const relativeMissile = "setting/fightskill/missile.txt"
	for _, directory := range gameServerDirectories() {
		if !isOperationalGameServerDirectory(directory) {
			continue
		}
		skillPath := filepath.Join(directory, filepath.FromSlash(relativeSkill))
		missilePath := filepath.Join(directory, filepath.FromSlash(relativeMissile))
		skillHash, skillErr := fileSHA256(skillPath)
		missileHash, missileErr := fileSHA256(missilePath)
		if skillErr != nil || missileErr != nil {
			continue
		}
		if skillHash != gscombat.CombatCostSkillSourceSHA256 ||
			missileHash != gscombat.CombatCostMissileSourceSHA256 {
			return fmt.Errorf("combat cost source mismatch gameserver=%q skill_sha256=%s missile_sha256=%s; regenerate with tools/combatcostgen",
				directory, skillHash, missileHash)
		}
		fmt.Printf("COMBAT_COST_MODEL_OK profiles=%d skill_sha256=%s missile_sha256=%s gameserver=%q\n",
			gscombat.CombatCostProfileCount(), skillHash, missileHash, directory)
		return nil
	}
	return fmt.Errorf("combat cost source verification could not find deployed %s and %s",
		relativeSkill, relativeMissile)
}

func fileSHA256(path string) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:]), nil
}
