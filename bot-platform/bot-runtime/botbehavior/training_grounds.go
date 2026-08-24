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

// level90TrainingGrounds là bảng bãi thật cho khoảng cấp 90-99, chép từ danh
// sách vận hành 24/08/2026 dưới dạng <pos=map,x,y> của lệnh GM. Trước đó khoảng
// cấp này chạy legacyGrounds(level95TrainingDestinations) — tám bãi một chỗ
// đứng, mỗi map đúng một điểm, và điểm đó là chỗ phù đưa tới chứ không phải chỗ
// có quái; đó là nguyên nhân của "no_eligible_shadow_target" ở cấp 9x, y hệt
// vết cũ đã sửa cho dưới cấp 90.
//
// Bảy bãi ba chỗ đứng đứng đầu để phần chia bãi đọc ra tier víp ngay; thứ tự
// trong bảng KHÔNG quyết định ai được bãi nào — trainingGroundAssignment lo việc
// đó theo bang và chức vụ.
var level90TrainingGrounds = []trainingGround{
	// Bãi víp: ba chỗ đứng.
	{MapID: 118, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1627, 3934}, [2]int32{1682, 3947}, [2]int32{1733, 3941})},
	{MapID: 114, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1907, 3472}, [2]int32{1858, 3446}, [2]int32{1882, 3373})},
	{MapID: 115, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1708, 3077}, [2]int32{1759, 3067}, [2]int32{1749, 2976})},
	{MapID: 115, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1498, 3129}, [2]int32{1441, 3134}, [2]int32{1461, 3045})},
	{MapID: 115, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1553, 3019}, [2]int32{1599, 2992}, [2]int32{1511, 2971})},
	{MapID: 121, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1612, 3082}, [2]int32{1562, 3040}, [2]int32{1567, 3107})},
	{MapID: 121, Tier: trainingGroundVIP, Spots: trainingSpots([2]int32{1705, 3097}, [2]int32{1722, 3008}, [2]int32{1789, 3012})},

	// Bãi trung bình: hai chỗ đứng.
	{MapID: 121, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1829, 3195}, [2]int32{1771, 3194})},
	{MapID: 121, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1769, 3091}, [2]int32{1822, 3113})},
	{MapID: 121, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1589, 3175}, [2]int32{1633, 3168})},
	{MapID: 119, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1725, 3193}, [2]int32{1779, 3211})},
	{MapID: 119, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1673, 3252}, [2]int32{1641, 3189})},
	{MapID: 117, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1597, 3016}, [2]int32{1597, 3064})},
	{MapID: 117, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1735, 3040}, [2]int32{1676, 2972})},
	{MapID: 117, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1759, 3252}, [2]int32{1689, 3254})},
	{MapID: 116, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1786, 3637}, [2]int32{1744, 3632})},
	{MapID: 116, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1932, 3736}, [2]int32{1866, 3695})},
	{MapID: 116, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1908, 3584}, [2]int32{1950, 3645})},
	{MapID: 116, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1965, 3509}, [2]int32{1921, 3439})},
	{MapID: 115, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1727, 2889}, [2]int32{1676, 2921})},
	{MapID: 118, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1679, 3765}, [2]int32{1736, 3773})},
	{MapID: 118, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1770, 3681}, [2]int32{1828, 3667})},
	{MapID: 118, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1696, 3646}, [2]int32{1649, 3645})},
	{MapID: 118, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1560, 3717}, [2]int32{1516, 3666})},
	{MapID: 118, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1469, 3635}, [2]int32{1461, 3544})},
	{MapID: 118, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1565, 3605}, [2]int32{1577, 3490})},
	{MapID: 118, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1829, 3569}, [2]int32{1886, 3584})},
	{MapID: 114, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1878, 3691}, [2]int32{1837, 3629})},
	{MapID: 114, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1876, 3295}, [2]int32{1815, 3342})},
	{MapID: 114, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1764, 3337}, [2]int32{1779, 3237})},
	{MapID: 114, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1719, 3301}, [2]int32{1673, 3256})},
	{MapID: 114, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1626, 3307}, [2]int32{1635, 3401})},
	{MapID: 114, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1653, 3597}, [2]int32{1705, 3616})},
	{MapID: 114, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1630, 3694}, [2]int32{1685, 3711})},
	{MapID: 114, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1742, 3763}, [2]int32{1789, 3831})},
	{MapID: 115, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1778, 3161}, [2]int32{1699, 3152})},
	{MapID: 121, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1655, 3394}, [2]int32{1598, 3388})},
	{MapID: 121, Tier: trainingGroundMedium, Spots: trainingSpots([2]int32{1536, 3539}, [2]int32{1630, 3526})},

	// Bãi lẻ: một chỗ đứng.
	{MapID: 121, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1591, 3477})},
	{MapID: 121, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1703, 3181})},
	{MapID: 119, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1559, 3779})},
	{MapID: 117, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1497, 3401})},
	{MapID: 117, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1408, 3322})},
	{MapID: 117, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1490, 3138})},
	{MapID: 117, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1497, 3261})},
	{MapID: 117, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1484, 2934})},
	{MapID: 117, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1421, 3077})},
	{MapID: 117, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1537, 3034})},
	{MapID: 117, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1698, 3108})},
	{MapID: 117, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1764, 3143})},
	{MapID: 115, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1555, 3170})},
	{MapID: 115, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1747, 3241})},
	{MapID: 114, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1640, 3790})},
	{MapID: 114, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1624, 3497})},
	{MapID: 114, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1683, 3462})},
	{MapID: 118, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1775, 3779})},
	{MapID: 118, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1634, 3796})},
	{MapID: 118, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1511, 3562})},
	{MapID: 118, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1629, 3541})},
	{MapID: 118, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1883, 3503})},
	{MapID: 118, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1822, 3466})},
	{MapID: 114, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1881, 3854})},
	{MapID: 114, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1919, 3746})},
	{MapID: 114, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1843, 3542})},
	{MapID: 116, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1835, 3420})},
	{MapID: 116, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1862, 3332})},
	{MapID: 116, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1880, 3271})},
	{MapID: 116, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1793, 3267})},
	{MapID: 116, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1732, 3249})},
	{MapID: 116, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1717, 3352})},
	{MapID: 119, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1618, 3749})},
	{MapID: 119, Tier: trainingGroundSingle, Spots: trainingSpots([2]int32{1666, 3630})},
}

// legacyGrounds dựng bãi một-chỗ-đứng từ bảng anchor cũ. Hai khoảng cấp trên
// (100-109, 110+) chưa có toạ độ bãi thật; giữ nguyên hành vi cũ ở đó thay vì
// bịa toạ độ.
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
	trainingBracket90:      level90TrainingGrounds,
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
