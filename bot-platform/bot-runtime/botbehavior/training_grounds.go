package botbehavior

import (
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// Bãi luyện công: một CHỖ ĐỨNG, không phải một điểm đến.
//
// Bản cũ chỉ giữ đúng một Anchor cho mỗi (khoảng cấp, số PT) và điểm đó là chỗ
// phù đưa tới, không phải chỗ có quái. Nhân vật tới nơi, đứng đúng chỗ, rồi
// gscombat.SelectTarget không tìm được mục tiêu nào trong bán kính
// phase6HardLeashRadius nên FUTURE_COMBAT_TARGET_SELECT trả
// "no_eligible_shadow_target" — 26.452 lượt trên log 24/08/2026 — và
// FUTURE_TRAIN_REPEAT chỉ đi lang thang ngẫu nhiên bằng Mover.Wander.
//
// Bảng dưới đây là toạ độ bãi thật: mỗi bãi có 1..3 CHỖ ĐỨNG, mỗi chỗ đứng phủ
// một cụm quái (khoảng 19 con). Nhân vật đứng một chỗ, dọn sạch cụm, rồi chạy
// sang chỗ kế tiếp trong cùng bãi và lặp lại.
//
// Toạ độ ghi bằng Ô, đúng như dạng <pos=map,x,y> của lệnh GM. mapdata dùng MPS
// nên phải nhân 32 (mapdata.CellSize) — xem trainingSpots.
type trainingGroundTier uint8

const (
	// trainingGroundSingle là bãi lẻ: một chỗ đứng.
	trainingGroundSingle trainingGroundTier = iota
	// trainingGroundMedium là bãi trung bình: hai chỗ đứng.
	trainingGroundMedium
	// trainingGroundVIP là bãi víp: ba chỗ đứng, dành cho PT của bang chủ và
	// trưởng lão.
	trainingGroundVIP
)

func (tier trainingGroundTier) String() string {
	switch tier {
	case trainingGroundVIP:
		return "vip"
	case trainingGroundMedium:
		return "medium"
	default:
		return "single"
	}
}

type trainingGround struct {
	MapID int32
	Tier  trainingGroundTier
	Spots []mapdata.Point
}

// trainingLevelBracket là khoảng cấp dùng để chọn bảng bãi. Tách khỏi cấp thật
// để lúc bổ sung bảng 9x/10x/11x chỉ phải thêm dữ liệu, không phải sửa logic.
type trainingLevelBracket uint8

const (
	trainingBracketNone trainingLevelBracket = iota
	trainingBracketUnder90
	trainingBracket90
	trainingBracket100
	trainingBracket110
)

func (bracket trainingLevelBracket) String() string {
	switch bracket {
	case trainingBracketUnder90:
		return "under90"
	case trainingBracket90:
		return "level90"
	case trainingBracket100:
		return "level100"
	case trainingBracket110:
		return "level110"
	default:
		return "none"
	}
}

// trainingGroundRef định danh một bãi bền vững qua mọi lần đăng nhập lại: chỉ
// gồm khoảng cấp và chỉ số trong bảng, không dính gì tới trạng thái trong game.
type trainingGroundRef struct {
	Bracket trainingLevelBracket
	Index   uint16
}

func (ref trainingGroundRef) valid() bool {
	return ref.Bracket != trainingBracketNone
}

func trainingBracketFor(level uint8) trainingLevelBracket {
	switch {
	case level < trainingMinLevel || level > trainingMaxLevel:
		return trainingBracketNone
	case level < 90:
		return trainingBracketUnder90
	case level < 100:
		return trainingBracket90
	case level < 110:
		return trainingBracket100
	default:
		return trainingBracket110
	}
}

// trainingSpots đổi toạ độ ô sang MPS. Một ô là mapdata.CellSize MPS và lệnh GM
// <pos=...> in đúng chỉ số ô, nên phép đổi là một phép nhân — không phải làm
// tròn về tâm ô. Kiểm chứng bằng bảng anchor cũ: map 110 anchor X=44224 =
// 1382*32, Y=104928 = 3279*32.
func trainingSpots(cells ...[2]int32) []mapdata.Point {
	points := make([]mapdata.Point, 0, len(cells))
	for _, cell := range cells {
		points = append(points, mapdata.Point{
			X: cell[0] * mapdata.CellSize,
			Y: cell[1] * mapdata.CellSize,
		})
	}
	return points
}

// under90TrainingGrounds là bảng bãi cho mọi nhân vật dưới cấp 90, chép nguyên
// từ danh sách vận hành. Bảy bãi víp đứng đầu để lúc chia còn dễ đọc; thứ tự
// trong bảng không quyết định ai được bãi nào — trainingGroundAssignment lo việc
// đó theo bang và chức vụ.
var under90TrainingGrounds = []trainingGround{
	// Bãi víp: ba chỗ đứng, dành cho PT bang chủ và trưởng lão.
	{MapID: 110, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1562, 2906}, [2]int32{1604, 2919}, [2]int32{1644, 2888})},
	{MapID: 108, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1961, 3216}, [2]int32{1990, 3262}, [2]int32{2012, 3175})},
	{MapID: 112, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1855, 3471}, [2]int32{1808, 3520}, [2]int32{1807, 3428})},
	{MapID: 109, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1847, 3803}, [2]int32{1907, 3881}, [2]int32{1852, 3875})},
	{MapID: 110, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1670, 3265}, [2]int32{1614, 3293}, [2]int32{1558, 3259})},
	{MapID: 108, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1872, 2956}, [2]int32{1833, 2998}, [2]int32{1811, 2900})},
	{MapID: 112, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1709, 3176}, [2]int32{1664, 3174}, [2]int32{1683, 3278})},

	// Bãi trung bình: hai chỗ đứng.
	{MapID: 110, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1380, 3228}, [2]int32{1382, 3166})},
	{MapID: 108, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1724, 3097}, [2]int32{1775, 3163})},
	{MapID: 107, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1976, 3490}, [2]int32{1966, 3569})},
	{MapID: 107, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1907, 3478}, [2]int32{1930, 3395})},
	{MapID: 110, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1434, 3194}, [2]int32{1481, 3148})},
	{MapID: 108, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1805, 3207}, [2]int32{1860, 3250})},
	{MapID: 109, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1925, 3676}, [2]int32{1880, 3704})},
	{MapID: 107, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1825, 3403}, [2]int32{1879, 3337})},
	{MapID: 110, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1473, 3034}, [2]int32{1472, 2948})},
	{MapID: 108, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1905, 3190}, [2]int32{1850, 3130})},
	{MapID: 109, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1859, 3598}, [2]int32{1908, 3591})},
	{MapID: 107, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1860, 3263}, [2]int32{1918, 3251})},
	{MapID: 110, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1423, 2915}, [2]int32{1377, 2948})},
	{MapID: 108, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{2006, 3113}, [2]int32{1956, 3073})},
	{MapID: 111, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1664, 3598}, [2]int32{1619, 3600})},
	{MapID: 107, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1808, 3317}, [2]int32{1741, 3331})},
	{MapID: 110, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1352, 3028}, [2]int32{1418, 3009})},
	{MapID: 108, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{2037, 3035}, [2]int32{2060, 2963})},
	{MapID: 111, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1740, 3242}, [2]int32{1679, 3236})},
	{MapID: 110, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1675, 2956}, [2]int32{1639, 2995})},
	{MapID: 108, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{2057, 2875}, [2]int32{2006, 2813})},
	{MapID: 111, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1869, 3269}, [2]int32{1947, 3286})},
	{MapID: 110, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1594, 2990}, [2]int32{1546, 3006})},
	{MapID: 108, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1943, 2763}, [2]int32{1896, 2812})},
	{MapID: 112, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1797, 3137}, [2]int32{1751, 3125})},
	{MapID: 110, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1606, 3090}, [2]int32{1647, 3124})},
	{MapID: 108, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1877, 2872}, [2]int32{1921, 2915})},
	{MapID: 112, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1797, 3247}, [2]int32{1737, 3250})},
	{MapID: 110, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1589, 3190}, [2]int32{1629, 3220})},
	{MapID: 112, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1898, 3735}, [2]int32{1856, 3774})},
	{MapID: 112, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1752, 3415}, [2]int32{1723, 3355})},

	// Bãi lẻ: một chỗ đứng.
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1678, 3333})},
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1613, 3343})},
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1615, 3424})},
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1614, 3517})},
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1682, 3546})},
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1685, 3633})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1600, 3417})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1475, 3494})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1482, 3582})},
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1736, 3682})},
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1790, 3764})},
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1745, 3816})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1515, 3694})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1606, 3759})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1684, 3745})},
	{MapID: 107, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1616, 3776})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1810, 3421})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1824, 3338})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1668, 3549})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1586, 3628})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1651, 3338})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1635, 3230})},
	{MapID: 113, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1566, 3324})},
}

// legacyGrounds dựng bãi một-chỗ-đứng từ bảng anchor cũ. Ba khoảng cấp trên
// chưa có toạ độ bãi thật; giữ nguyên hành vi cũ ở đó thay vì bịa toạ độ.
func legacyGrounds(destinations []trainingDestination) []trainingGround {
	grounds := make([]trainingGround, 0, len(destinations))
	for _, destination := range destinations {
		grounds = append(grounds, trainingGround{
			MapID: destination.MapID, Tier: trainingGroundSingle,
			Spots: []mapdata.Point{destination.Anchor},
		})
	}
	return grounds
}

var trainingGroundTables = map[trainingLevelBracket][]trainingGround{
	trainingBracketUnder90: under90TrainingGrounds,
	trainingBracket90:      legacyGrounds(level95TrainingDestinations[:]),
	trainingBracket100:     legacyGrounds(level105TrainingDestinations[:]),
	trainingBracket110:     legacyGrounds(level115TrainingDestinations[:]),
}

func trainingGroundFor(ref trainingGroundRef) (trainingGround, bool) {
	table := trainingGroundTables[ref.Bracket]
	if int(ref.Index) >= len(table) {
		return trainingGround{}, false
	}
	ground := table[ref.Index]
	if len(ground.Spots) == 0 || ground.MapID <= 0 {
		return trainingGround{}, false
	}
	return ground, true
}
