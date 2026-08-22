package botbehavior

// Activity IDs share the future catalog. Tống Kim is registered by its typed
// controller; the remaining activity families stay catalog-only.
const (
	TaskIDFutureBossCreateTeam TaskID = "FUTURE_BOSS_CREATE_TEAM"
	TaskIDFutureBossGather     TaskID = "FUTURE_BOSS_GATHER"
	TaskIDFutureBossFight      TaskID = "FUTURE_BOSS_FIGHT"

	TaskIDFutureBHDCreateTeam TaskID = "FUTURE_BHD_CREATE_TEAM"
	TaskIDFutureBHDRegister   TaskID = "FUTURE_BHD_REGISTER"
	TaskIDFutureBHDFloor1     TaskID = "FUTURE_BHD_FLOOR_1"
	TaskIDFutureBHDFloor2     TaskID = "FUTURE_BHD_FLOOR_2"
	TaskIDFutureBHDFloor3     TaskID = "FUTURE_BHD_FLOOR_3"
	TaskIDFutureBHDExit       TaskID = "FUTURE_BHD_EXIT"

	TaskIDFutureTKCreateTeam TaskID = "FUTURE_TK_CREATE_TEAM"
	TaskIDFutureTKRegister   TaskID = "FUTURE_TK_REGISTER"
	TaskIDFutureTKMove       TaskID = "FUTURE_TK_MOVE"
	TaskIDFutureTKCombat     TaskID = "FUTURE_TK_COMBAT"
	TaskIDFutureTKReward     TaskID = "FUTURE_TK_REWARD"

	TaskIDFutureTSHCreateTeam  TaskID = "FUTURE_TSH_CREATE_TEAM"
	TaskIDFutureTSHRegister    TaskID = "FUTURE_TSH_REGISTER"
	TaskIDFutureTSHMove        TaskID = "FUTURE_TSH_MOVE"
	TaskIDFutureTSHCombat      TaskID = "FUTURE_TSH_COMBAT"
	TaskIDFutureTSHDeathReturn TaskID = "FUTURE_TSH_DEATH_RETURN"

	TaskIDFutureTerritoryCreateTeam   TaskID = "FUTURE_TERRITORY_CREATE_TEAM"
	TaskIDFutureTerritoryGather       TaskID = "FUTURE_TERRITORY_GATHER"
	TaskIDFutureTerritoryAttackDefend TaskID = "FUTURE_TERRITORY_ATTACK_DEFEND"
	TaskIDFutureTerritoryReward       TaskID = "FUTURE_TERRITORY_REWARD"

	TaskIDFutureSiegeCreateTeam TaskID = "FUTURE_SIEGE_CREATE_TEAM"
	TaskIDFutureSiegeRegister   TaskID = "FUTURE_SIEGE_REGISTER"
	TaskIDFutureSiegeMove       TaskID = "FUTURE_SIEGE_MOVE"
	TaskIDFutureSiegeReward     TaskID = "FUTURE_SIEGE_REWARD"

	TaskIDFutureTrainCreateTeam    TaskID = "FUTURE_TRAIN_CREATE_TEAM"
	TaskIDFutureTrainMoveRoute     TaskID = "FUTURE_TRAIN_MOVE_ROUTE"
	TaskIDFutureTrainClearMonsters TaskID = "FUTURE_TRAIN_CLEAR_MONSTERS"
	TaskIDFutureTrainRepeat        TaskID = "FUTURE_TRAIN_REPEAT"
	TaskIDFutureDailyRestart       TaskID = "FUTURE_DAILY_RESTART"
)

// Phase 6 IDs reserve scheduler state only. Gameplay, combat, solver, and
// packet logic intentionally do not exist in this phase.
const (
	TaskIDFuturePotentialReset          TaskID = "FUTURE_POTENTIAL_RESET"
	TaskIDFuturePotentialAllocate       TaskID = "FUTURE_POTENTIAL_ALLOCATE"
	TaskIDFutureSkillReset              TaskID = "FUTURE_SKILL_RESET"
	TaskIDFutureSkillAllocate           TaskID = "FUTURE_SKILL_ALLOCATE"
	TaskIDFutureManualEnsure            TaskID = "FUTURE_MANUAL_ENSURE"
	TaskIDFutureManualTrain             TaskID = "FUTURE_MANUAL_TRAIN"
	TaskIDFutureFormationEnsure         TaskID = "FUTURE_FORMATION_ENSURE"
	TaskIDFutureAuraSelect              TaskID = "FUTURE_AURA_SELECT"
	TaskIDFutureSelfBuff                TaskID = "FUTURE_SELF_BUFF"
	TaskIDFutureTeamBuff                TaskID = "FUTURE_TEAM_BUFF"
	TaskIDFutureCombatPrepare           TaskID = "FUTURE_COMBAT_PREPARE"
	TaskIDFutureCombatTargetSelect      TaskID = "FUTURE_COMBAT_TARGET_SELECT"
	TaskIDFutureCombatApproach          TaskID = "FUTURE_COMBAT_APPROACH"
	TaskIDFutureCombatCast              TaskID = "FUTURE_COMBAT_CAST"
	TaskIDFutureCombatRotation          TaskID = "FUTURE_COMBAT_ROTATION"
	TaskIDFuturePartyCombat             TaskID = "FUTURE_PARTY_COMBAT"
	TaskIDFutureFollowCombatArbitration TaskID = "FUTURE_FOLLOW_COMBAT_ARBITRATION"
	TaskIDFutureDeathDetect             TaskID = "FUTURE_DEATH_DETECT"
	TaskIDFutureReviveRecovery          TaskID = "FUTURE_REVIVE_RECOVERY"
	TaskIDFuturePostReviveReconcile     TaskID = "FUTURE_POST_REVIVE_RECONCILE"
	TaskIDFutureCombatRegroup           TaskID = "FUTURE_COMBAT_REGROUP"
	TaskIDFutureCombatSurvival          TaskID = "FUTURE_COMBAT_SURVIVAL"
)

// FutureTaskDefinitions is deliberately separate from CurrentTaskDefinitions
// and from TaskScheduler.Register. Merely declaring a future task cannot make
// it READY or allow it to emit an action.
var FutureTaskDefinitions = []TaskDefinition{
	futureEventTask(TaskIDFutureBossCreateTeam, TaskGroupFutureBoss, 2100,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotEvent}, nil, TeamPurposeBoss,
		[]LeaseKind{LeaseAction}, "Create the configured boss party"),
	futureEventTask(TaskIDFutureBossGather, TaskGroupFutureBoss, 2090,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotEvent}, []TaskID{TaskIDFutureBossCreateTeam},
		TeamPurposeBoss, []LeaseKind{LeaseAction, LeaseMovement}, "Gather the boss party at a coordinate"),
	futureEventTask(TaskIDFutureBossFight, TaskGroupFutureBoss, 2080,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotEvent},
		[]TaskID{TaskIDFutureBossGather}, TeamPurposeBoss,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Coordinate the boss fight"),

	futureEventTask(TaskIDFutureBHDCreateTeam, TaskGroupFutureBachHoDuong, 2070,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotEvent}, nil, TeamPurposeEvent,
		[]LeaseKind{LeaseAction}, "Create the Bach Ho Duong party"),
	futureEventTask(TaskIDFutureBHDRegister, TaskGroupFutureBachHoDuong, 2060,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotEvent}, []TaskID{TaskIDFutureBHDCreateTeam},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseMovement, LeaseDialog}, "Register for Bach Ho Duong"),
	futureEventTask(TaskIDFutureBHDFloor1, TaskGroupFutureBachHoDuong, 2050,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotEvent},
		[]TaskID{TaskIDFutureBHDRegister}, TeamPurposeEvent,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Run Bach Ho Duong floor 1"),
	futureEventTask(TaskIDFutureBHDFloor2, TaskGroupFutureBachHoDuong, 2040,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotEvent},
		[]TaskID{TaskIDFutureBHDFloor1}, TeamPurposeEvent,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Run Bach Ho Duong floor 2"),
	futureEventTask(TaskIDFutureBHDFloor3, TaskGroupFutureBachHoDuong, 2030,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotEvent},
		[]TaskID{TaskIDFutureBHDFloor2}, TeamPurposeEvent,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Run Bach Ho Duong floor 3"),
	futureEventTask(TaskIDFutureBHDExit, TaskGroupFutureBachHoDuong, 2020,
		[]SnapshotKind{SnapshotWorld, SnapshotEvent}, []TaskID{TaskIDFutureBHDFloor3}, TeamPurposeEvent,
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseDialog}, "Exit Bach Ho Duong safely"),

	futureEventTask(TaskIDFutureTKCreateTeam, TaskGroupFutureTongKim, 2010,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotEvent}, nil, TeamPurposeEvent,
		[]LeaseKind{LeaseAction}, "Create the Tong Kim party"),
	futureEventTask(TaskIDFutureTKRegister, TaskGroupFutureTongKim, 2000,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotEvent}, []TaskID{TaskIDFutureTKCreateTeam},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseMovement, LeaseDialog}, "Register for Tong Kim"),
	futureEventTask(TaskIDFutureTKMove, TaskGroupFutureTongKim, 1990,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotEvent}, []TaskID{TaskIDFutureTKRegister},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseMovement}, "Move inside Tong Kim"),
	futureEventTask(TaskIDFutureTKCombat, TaskGroupFutureTongKim, 1980,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotEvent},
		[]TaskID{TaskIDFutureTKMove}, TeamPurposeEvent,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Coordinate Tong Kim combat"),
	futureEventTask(TaskIDFutureTKReward, TaskGroupFutureTongKim, 1970,
		[]SnapshotKind{SnapshotWorld, SnapshotEvent}, []TaskID{TaskIDFutureTKCombat}, TeamPurposeEvent,
		[]LeaseKind{LeaseAction, LeaseDialog}, "Receive the Tong Kim reward"),

	futureEventTask(TaskIDFutureTSHCreateTeam, TaskGroupFutureTanThuyHoang, 1960,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotEvent}, nil, TeamPurposeEvent,
		[]LeaseKind{LeaseAction}, "Create the Tan Thuy Hoang party"),
	futureEventTask(TaskIDFutureTSHRegister, TaskGroupFutureTanThuyHoang, 1950,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotEvent}, []TaskID{TaskIDFutureTSHCreateTeam},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseMovement, LeaseDialog}, "Register for Tan Thuy Hoang"),
	futureEventTask(TaskIDFutureTSHMove, TaskGroupFutureTanThuyHoang, 1940,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotEvent}, []TaskID{TaskIDFutureTSHRegister},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseMovement}, "Move inside Tan Thuy Hoang"),
	futureEventTask(TaskIDFutureTSHCombat, TaskGroupFutureTanThuyHoang, 1930,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotEvent},
		[]TaskID{TaskIDFutureTSHMove}, TeamPurposeEvent,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Coordinate Tan Thuy Hoang combat"),
	futureEventTask(TaskIDFutureTSHDeathReturn, TaskGroupFutureTanThuyHoang, 2120,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotEvent}, []TaskID{TaskIDFutureTSHRegister},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseMovement}, "Return after death or floor drop"),

	futureEventTask(TaskIDFutureTerritoryCreateTeam, TaskGroupFutureTerritory, 1920,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotEvent}, nil, TeamPurposeEvent,
		[]LeaseKind{LeaseAction}, "Create the territory-war party"),
	futureEventTask(TaskIDFutureTerritoryGather, TaskGroupFutureTerritory, 1910,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotEvent}, []TaskID{TaskIDFutureTerritoryCreateTeam},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseMovement}, "Gather for territory war"),
	futureEventTask(TaskIDFutureTerritoryAttackDefend, TaskGroupFutureTerritory, 1900,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotEvent},
		[]TaskID{TaskIDFutureTerritoryGather}, TeamPurposeEvent,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Attack or defend territory"),
	futureEventTask(TaskIDFutureTerritoryReward, TaskGroupFutureTerritory, 1890,
		[]SnapshotKind{SnapshotWorld, SnapshotEvent}, []TaskID{TaskIDFutureTerritoryAttackDefend},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseDialog}, "Receive territory-war rewards"),

	futureEventTask(TaskIDFutureSiegeCreateTeam, TaskGroupFutureSiege, 1880,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotEvent}, nil, TeamPurposeEvent,
		[]LeaseKind{LeaseAction}, "Create the siege party"),
	futureEventTask(TaskIDFutureSiegeRegister, TaskGroupFutureSiege, 1870,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotEvent}, []TaskID{TaskIDFutureSiegeCreateTeam},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseMovement, LeaseDialog}, "Register for siege"),
	futureEventTask(TaskIDFutureSiegeMove, TaskGroupFutureSiege, 1860,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotEvent}, []TaskID{TaskIDFutureSiegeRegister},
		TeamPurposeEvent, []LeaseKind{LeaseAction, LeaseMovement}, "Move during siege"),
	futureEventTask(TaskIDFutureSiegeReward, TaskGroupFutureSiege, 1850,
		[]SnapshotKind{SnapshotWorld, SnapshotEvent}, []TaskID{TaskIDFutureSiegeMove}, TeamPurposeEvent,
		[]LeaseKind{LeaseAction, LeaseDialog}, "Receive siege rewards"),

	futureTask(TaskIDFutureTrainCreateTeam, TaskGroupFutureTrain, 1840,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam}, nil, TeamPurposeTrain,
		false, EventConflictAllow, []LeaseKind{LeaseAction}, false, "Create a training party"),
	futureTask(TaskIDFutureTrainMoveRoute, TaskGroupFutureTrain, 1830,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam}, []TaskID{TaskIDFutureTrainCreateTeam}, TeamPurposeTrain,
		false, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, false, "Move along a training route"),
	futureTask(TaskIDFutureTrainClearMonsters, TaskGroupFutureTrain, 1820,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam}, []TaskID{TaskIDFutureTrainMoveRoute},
		TeamPurposeTrain, false, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, false,
		"Clear monsters on a training route"),
	futureTask(TaskIDFutureTrainRepeat, TaskGroupFutureTrain, 1810,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam}, []TaskID{TaskIDFutureTrainClearMonsters},
		TeamPurposeTrain, false, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, false,
		"Repeat the training route"),
	futureTask(TaskIDFutureDailyRestart, TaskGroupFutureTrain, 1800,
		[]SnapshotKind{SnapshotServerTime}, nil, TeamPurposeNone, false, EventConflictAllow, nil, false,
		"Reconcile daily workflows after the server day changes"),

	futurePhase6Task(TaskIDFuturePotentialReset, 1700,
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory}, nil,
		[]LeaseKind{LeaseAction, LeaseItem, LeaseDialog}, true, "Reset potential points when a future build requires it"),
	futurePhase6Task(TaskIDFuturePotentialAllocate, 1690,
		[]SnapshotKind{SnapshotCharacter}, []TaskID{TaskIDFuturePotentialReset},
		[]LeaseKind{LeaseAction}, true, "Allocate potential points for the future character build"),
	futurePhase6Task(TaskIDFutureSkillReset, 1680,
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory}, nil,
		[]LeaseKind{LeaseAction, LeaseItem, LeaseDialog}, true, "Reset skill points after level or build changes"),
	futurePhase6Task(TaskIDFutureSkillAllocate, 1670,
		[]SnapshotKind{SnapshotCharacter}, []TaskID{TaskIDFutureSkillReset},
		[]LeaseKind{LeaseAction}, true, "Allocate skills by faction, route, and level"),
	futurePhase6Task(TaskIDFutureManualEnsure, 1660,
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory, SnapshotEquipment}, nil,
		[]LeaseKind{LeaseAction, LeaseItem, LeaseDialog}, true, "Ensure the required manual is owned and equipped"),
	futurePhase6Task(TaskIDFutureManualTrain, 1650,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment}, []TaskID{TaskIDFutureManualEnsure},
		[]LeaseKind{LeaseAction}, true, "Train manual level or experience"),
	futurePhase6Task(TaskIDFutureFormationEnsure, 1640,
		[]SnapshotKind{SnapshotInventory, SnapshotEquipment}, nil,
		[]LeaseKind{LeaseAction, LeaseItem, LeaseDialog}, true, "Ensure a formation item is owned and equipped"),
	futurePhase6Task(TaskIDFutureAuraSelect, 1630,
		[]SnapshotKind{SnapshotCharacter}, nil, []LeaseKind{LeaseAction}, false,
		"Select the appropriate aura after login or a verified skill change"),
	futurePhase6Task(TaskIDFutureSelfBuff, 1620,
		[]SnapshotKind{SnapshotCharacter}, []TaskID{TaskIDFutureAuraSelect}, []LeaseKind{LeaseAction}, false,
		"Maintain self buffs"),
	futurePhase6Task(TaskIDFutureTeamBuff, 1610,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam}, []TaskID{TaskIDFutureSelfBuff},
		[]LeaseKind{LeaseAction}, false, "Buff party members"),
	futurePhase6Task(TaskIDFutureCombatPrepare, 1600,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment, SnapshotInventory},
		[]TaskID{TaskIDFutureAuraSelect, TaskIDFutureSelfBuff}, []LeaseKind{LeaseAction}, false,
		"Validate character state before combat"),
	futurePhase6Task(TaskIDFutureCombatTargetSelect, 1590,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam}, []TaskID{TaskIDFutureCombatPrepare},
		nil, false, "Select a shared or individual combat target"),
	futurePhase6Task(TaskIDFutureCombatApproach, 1580,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld}, []TaskID{TaskIDFutureCombatTargetSelect},
		[]LeaseKind{LeaseAction, LeaseMovement}, false, "Approach the target to skill range"),
	futurePhase6Task(TaskIDFutureCombatRotation, 1570,
		[]SnapshotKind{SnapshotCharacter}, []TaskID{TaskIDFutureCombatTargetSelect}, nil, false,
		"Choose the faction and route skill rotation"),
	futurePhase6Task(TaskIDFutureCombatCast, 1560,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld},
		[]TaskID{TaskIDFutureCombatApproach, TaskIDFutureCombatRotation}, []LeaseKind{LeaseAction}, false,
		"Cast one selected skill"),
	futurePhase6Task(TaskIDFuturePartyCombat, 1550,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam},
		[]TaskID{TaskIDFutureCombatTargetSelect, TaskIDFutureCombatRotation}, []LeaseKind{LeaseAction}, false,
		"Coordinate party combat targets and actions"),
	futurePhase6Task(TaskIDFutureFollowCombatArbitration, 1540,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam}, []TaskID{TaskIDFuturePartyCombat},
		[]LeaseKind{LeaseAction, LeaseMovement}, false, "Arbitrate follow movement against combat movement"),
	futurePhase6Task(TaskIDFutureDeathDetect, 2200,
		[]SnapshotKind{SnapshotCharacter}, nil, nil, false, "Detect death and invalidate old actions"),
	futurePhase6Task(TaskIDFutureReviveRecovery, 2190,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld}, []TaskID{TaskIDFutureDeathDetect},
		[]LeaseKind{LeaseAction}, false, "Wait for revive and synchronize character state"),
	futurePhase6Task(TaskIDFuturePostReviveReconcile, 2180,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment}, []TaskID{TaskIDFutureReviveRecovery},
		[]LeaseKind{LeaseAction}, false, "Restore aura and buffs lost after revive"),
	futurePhase6Task(TaskIDFutureCombatRegroup, 2170,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam}, []TaskID{TaskIDFuturePostReviveReconcile},
		[]LeaseKind{LeaseAction, LeaseMovement}, false, "Regroup with the party leader after combat or revive"),
	futurePhase6Task(TaskIDFutureCombatSurvival, 2420,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotInventory, SnapshotCombat}, nil,
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, false,
		"Keep a combat role alive with medicine, retreat, and return formation"),
}

func FutureTaskDefinition(id TaskID) (TaskDefinition, bool) {
	for _, definition := range FutureTaskDefinitions {
		if definition.TaskID == id {
			return cloneTaskDefinition(definition), true
		}
	}
	return TaskDefinition{}, false
}

func futureEventTask(id TaskID, group TaskGroup, priority int, snapshots []SnapshotKind,
	dependencies []TaskID, purpose TeamPurpose, leases []LeaseKind, description string) TaskDefinition {
	definition := futureTask(id, group, priority, snapshots, dependencies, purpose, false,
		EventConflictRequireActive, leases, true, description)
	definition.RequiredActivityType = activityTypeForTaskGroup(group)
	return definition
}

func activityTypeForTaskGroup(group TaskGroup) ActivityType {
	switch group {
	case TaskGroupFutureBoss:
		return ActivityWorldBoss
	case TaskGroupFutureTongKim:
		return ActivityTongKim
	case TaskGroupFutureTanThuyHoang:
		return ActivityQin
	case TaskGroupFutureBachHoDuong:
		return ActivityBHD
	case TaskGroupFutureTerritory:
		return ActivityTerritory
	case TaskGroupFutureSiege:
		return ActivitySiege
	default:
		return ActivityNone
	}
}

func futurePhase6Task(id TaskID, priority int, snapshots []SnapshotKind, dependencies []TaskID,
	leases []LeaseKind, itemConflict bool, description string) TaskDefinition {
	return futureTask(id, TaskGroupFuturePhase6, priority, snapshots, dependencies, TeamPurposeNone,
		false, EventConflictAllow, leases, itemConflict, description)
}

func futureTask(id TaskID, group TaskGroup, priority int, snapshots []SnapshotKind,
	dependencies []TaskID, purpose TeamPurpose, safeZone bool, eventPolicy EventConflictPolicy,
	leases []LeaseKind, itemConflict bool, description string) TaskDefinition {
	return TaskDefinition{
		TaskID: id, TaskGroup: group, Priority: priority,
		RequiredSnapshots: cloneSnapshotKinds(snapshots), Dependencies: cloneTaskIDs(dependencies),
		TeamPurpose: purpose, SafeZoneRequired: safeZone, EventConflictPolicy: eventPolicy,
		RequiredLeases: cloneLeaseKinds(leases), ConflictsWithItemWorkflow: itemConflict,
		Description: description,
	}
}
