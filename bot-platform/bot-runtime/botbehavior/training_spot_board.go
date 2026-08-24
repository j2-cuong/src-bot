package botbehavior

import (
	"sort"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/mapdata"
	"kiemthe/bot-platform/bot-runtime/organization"
)

// Điều phối chỗ đứng luyện công.
//
// Đơn vị chia là MỘT CHỖ ĐỨNG, không phải cả bãi. Bảng dưới cấp 90 có 7 bãi víp
// (3 chỗ), 31 bãi trung bình (2 chỗ) và 23 bãi lẻ (1 chỗ) — tổng 106 chỗ đứng
// cho tối đa 160 PT trong catalog. Chia theo bãi thì 61 PT có chỗ và 99 PT còn
// lại đứng không; chia theo chỗ đứng thì mọi PT online đều có phần.

// trainingSpotRef định danh một chỗ đứng, bền vững qua mọi lần đăng nhập lại.
type trainingSpotRef struct {
	Bracket trainingLevelBracket
	Ground  uint16
	Spot    uint16
}

func (ref trainingSpotRef) groundRef() trainingGroundRef {
	return trainingGroundRef{Bracket: ref.Bracket, Index: ref.Ground}
}

// trainingSpotPoint tra map và toạ độ của một chỗ đứng.
func trainingSpotPoint(ref trainingSpotRef) (int32, mapdata.Point, bool) {
	ground, ok := trainingGroundFor(ref.groundRef())
	if !ok || int(ref.Spot) >= len(ground.Spots) {
		return 0, mapdata.Point{}, false
	}
	return ground.MapID, ground.Spots[ref.Spot], true
}

func trainingGroundSpotRefs(ref trainingGroundRef) []trainingSpotRef {
	ground, ok := trainingGroundFor(ref)
	if !ok {
		return nil
	}
	refs := make([]trainingSpotRef, 0, len(ground.Spots))
	for index := range ground.Spots {
		refs = append(refs, trainingSpotRef{
			Bracket: ref.Bracket, Ground: ref.Index, Spot: uint16(index)})
	}
	return refs
}

// trainingTeamRank là thứ hạng của một PT khi chia chỗ đứng: nhỏ hơn thì được ưu
// tiên. Lấy từ chức vụ BANG của tộc mà đội trưởng PT thuộc về.
type trainingTeamRank struct {
	tongIndex int
	office    int
	number    uint16
}

const (
	trainingRankMaster = iota
	trainingRankViceMaster
	trainingRankElder
	trainingRankMember
)

// trainingSpotsPerLeaderTeam là trần chỗ đứng của một PT. Ba là trần thật của dữ
// liệu: bãi lớn nhất có ba chỗ đứng, và một PT sáu người không dàn nổi quá ba
// cụm quái mà vẫn giữ được leash.
const trainingSpotsPerLeaderTeam = 3

func trainingOfficeRank(office accounts.TongOffice) int {
	switch office {
	case accounts.TongOfficeMaster:
		return trainingRankMaster
	case accounts.TongOfficeViceMaster:
		return trainingRankViceMaster
	case accounts.TongOfficeElder:
		return trainingRankElder
	default:
		return trainingRankMember
	}
}

// trainingAssignment là phần TĨNH của việc chia bãi: bãi nhà của từng PT và danh
// sách bãi thuộc từng bang. Phần động — ai đang luyện, mỗi PT được mấy chỗ đứng
// — do bảng điều phối lo.
type trainingAssignment struct {
	home   map[uint16]trainingGroundRef
	ranks  map[uint16]trainingTeamRank
	byTong [][]trainingGroundRef
}

var trainingAssignmentCache = struct {
	sync.Mutex
	catalog *organization.Catalog
	byLevel map[trainingLevelBracket]*trainingAssignment
}{}

func trainingAssignmentFor(catalog *organization.Catalog,
	bracket trainingLevelBracket) *trainingAssignment {

	if catalog == nil || bracket == trainingBracketNone {
		return nil
	}
	trainingAssignmentCache.Lock()
	defer trainingAssignmentCache.Unlock()
	if trainingAssignmentCache.catalog != catalog {
		trainingAssignmentCache.catalog = catalog
		trainingAssignmentCache.byLevel = make(map[trainingLevelBracket]*trainingAssignment)
	}
	if assignment, exists := trainingAssignmentCache.byLevel[bracket]; exists {
		return assignment
	}
	assignment := buildTrainingAssignment(catalog, bracket)
	trainingAssignmentCache.byLevel[bracket] = assignment
	return assignment
}

// buildTrainingAssignment chia bãi ĐỀU CHO MỖI BANG rồi mới xếp trong bang.
//
// Chia hai tầng chứ không rải thẳng theo số PT, vì yêu cầu vận hành là "chia đều
// cho mỗi bang": rải thẳng thì bang đông PT ăn hết bãi víp còn bang ít PT không
// có cái nào.
//
// Trong một bang, PT xếp theo chức vụ bang của tộc đội trưởng (bang chủ, phó
// bang chủ, trưởng lão, rồi bang viên); danh sách bãi của bang cũng xếp víp
// trước. Nhờ hai thứ tự đó khớp nhau, bãi nhà của PT bang chủ luôn là một bãi
// víp ba chỗ đứng — đúng cái mà luật "bất khả xâm phạm" cần để bám vào.
func buildTrainingAssignment(catalog *organization.Catalog,
	bracket trainingLevelBracket) *trainingAssignment {

	table := trainingGroundTables[bracket]
	assignment := &trainingAssignment{
		home:  make(map[uint16]trainingGroundRef),
		ranks: make(map[uint16]trainingTeamRank),
	}
	if len(table) == 0 {
		return assignment
	}

	tongNames := catalog.TongNames()
	tongIndex := make(map[string]int, len(tongNames))
	for index, name := range tongNames {
		tongIndex[strings.ToLower(strings.TrimSpace(name))] = index
	}
	tongCount := len(tongNames)
	if tongCount == 0 {
		tongCount = 1
	}

	teamsByTong := make([][]trainingTeamRank, tongCount)
	for _, number := range catalog.TeamNumbers() {
		rank := trainingTeamRank{office: trainingRankMember, number: number}
		if spec, ok := catalog.Team(number); ok && spec != nil {
			if info, known := catalog.Role(spec.LeaderName); known {
				if index, found := tongIndex[strings.ToLower(strings.TrimSpace(info.TongName))]; found {
					rank.tongIndex = index
				}
				// Chỉ PT do CHÍNH tộc trưởng cầm đầu mới mang chức vụ bang của
				// tộc đó.
				//
				// KinSpec.TongOffice là chức vụ của cả TỘC trong bang, mà một tộc
				// trải qua nhiều PT: tộc ThiênKiếm giữ ghế bang chủ thì mọi PT có
				// đội trưởng thuộc tộc đó đều đọc ra "bang chủ". Lấy nguyên si sẽ
				// có nhiều PT cùng đòi giữ trọn một bãi víp theo luật bất khả xâm
				// phạm, và số bãi víp bị giữ vượt xa số bãi víp có thật.
				//
				// Bang chủ là MỘT NHÂN VẬT. PT của người đó là PT mà người đó làm
				// đội trưởng — không phải mọi PT có người cùng tộc.
				if kin, found := catalog.Kin(info.KinName); found && kin != nil &&
					strings.EqualFold(strings.TrimSpace(kin.LeaderName),
						strings.TrimSpace(spec.LeaderName)) {
					rank.office = trainingOfficeRank(kin.TongOffice)
				}
			}
		}
		assignment.ranks[number] = rank
		teamsByTong[rank.tongIndex] = append(teamsByTong[rank.tongIndex], rank)
	}
	for index := range teamsByTong {
		teams := teamsByTong[index]
		sort.Slice(teams, func(a, b int) bool {
			if teams[a].office != teams[b].office {
				return teams[a].office < teams[b].office
			}
			return teams[a].number < teams[b].number
		})
	}

	// Rải từng hạng bãi vòng tròn qua các bang, nên bang nào cũng có phần
	// víp/trung bình/lẻ tương đương nhau.
	assignment.byTong = make([][]trainingGroundRef, tongCount)
	for _, tier := range []trainingGroundTier{
		trainingGroundVIP, trainingGroundMedium, trainingGroundSingle} {
		position := 0
		for index, ground := range table {
			if ground.Tier != tier {
				continue
			}
			owner := position % tongCount
			position++
			assignment.byTong[owner] = append(assignment.byTong[owner],
				trainingGroundRef{Bracket: bracket, Index: uint16(index)})
		}
	}

	for tong, teams := range teamsByTong {
		grounds := assignment.byTong[tong]
		if len(grounds) == 0 {
			continue
		}
		for position, team := range teams {
			assignment.home[team.number] = grounds[position%len(grounds)]
		}
	}
	return assignment
}

// trainingBoardHeartbeatTTL là hạn một PT còn được tính là ĐANG LUYỆN.
//
// Ngắn thôi: yêu cầu vận hành là PT rời cuộc thì chỗ đứng phải sang tay PT còn
// online, và PT vừa lên bãi thì phải được chia lại ngay. Mỗi nhịp quan sát của
// TrainingController là một lần đập nhịp, nên hai phút đủ chịu một lần đổi
// GameServer mà vẫn nhả nhanh khi nhân vật thật sự rời cuộc.
const trainingBoardHeartbeatTTL = 2 * time.Minute

type trainingBoardTeam struct {
	rank   trainingTeamRank
	seenAt time.Time
}

var processTrainingBoard = struct {
	sync.Mutex
	catalog  *organization.Catalog
	bracket  trainingLevelBracket
	teams    map[uint16]trainingBoardTeam
	spots    map[uint16][]trainingSpotRef
	revision uint64
}{
	teams: make(map[uint16]trainingBoardTeam),
	spots: make(map[uint16][]trainingSpotRef),
}

// trainingBoardClaim đăng ký PT vào bảng điều phối và trả về phần chỗ đứng của
// nó cùng số hiệu bản chia hiện hành.
//
// Gọi mỗi nhịp quan sát. Bảng chỉ chia lại khi TẬP PT ĐANG LUYỆN đổi — thêm một
// PT vừa lên bãi, hoặc một PT hết hạn đập nhịp — nên nhịp gọi dày không sinh
// xáo trộn.
func trainingBoardClaim(catalog *organization.Catalog, bracket trainingLevelBracket,
	teamNumber uint16, now time.Time) ([]trainingSpotRef, uint64, bool) {

	if catalog == nil || bracket == trainingBracketNone || teamNumber == 0 {
		return nil, 0, false
	}
	assignment := trainingAssignmentFor(catalog, bracket)
	if assignment == nil || len(assignment.ranks) == 0 {
		return nil, 0, false
	}
	rank, known := assignment.ranks[teamNumber]
	if !known {
		return nil, 0, false
	}

	processTrainingBoard.Lock()
	defer processTrainingBoard.Unlock()
	if processTrainingBoard.catalog != catalog || processTrainingBoard.bracket != bracket {
		processTrainingBoard.catalog = catalog
		processTrainingBoard.bracket = bracket
		processTrainingBoard.teams = make(map[uint16]trainingBoardTeam)
		processTrainingBoard.spots = make(map[uint16][]trainingSpotRef)
	}

	changed := false
	for number, team := range processTrainingBoard.teams {
		if now.Sub(team.seenAt) > trainingBoardHeartbeatTTL {
			delete(processTrainingBoard.teams, number)
			delete(processTrainingBoard.spots, number)
			changed = true
		}
	}
	if _, exists := processTrainingBoard.teams[teamNumber]; !exists {
		changed = true
	}
	processTrainingBoard.teams[teamNumber] = trainingBoardTeam{rank: rank, seenAt: now}
	if changed {
		replanTrainingBoardLocked(assignment)
	}
	spots := processTrainingBoard.spots[teamNumber]
	if len(spots) == 0 {
		return nil, processTrainingBoard.revision, false
	}
	return spots, processTrainingBoard.revision, true
}

// trainingBoardPeek đọc phần chỗ đứng đã chia cho một PT mà KHÔNG đập nhịp.
//
// Tách khỏi trainingBoardClaim có chủ ý. Bảng chỉ được đếm những PT THẬT SỰ đi
// luyện: một PT còn đang chế đồ trong thành mà vẫn giữ chỗ thì bãi víp bị khoá
// bởi người không dùng tới, và đó đúng là cái mà yêu cầu "chia bãi của người
// đang ở bãi train và người vừa mới lên" muốn tránh. Nhưng bước xét admission
// lại cần biết điểm đến TRƯỚC khi kết luận có được đi luyện hay không — nên nó
// dùng đường xem này.
func trainingBoardPeek(catalog *organization.Catalog, bracket trainingLevelBracket,
	teamNumber uint16) ([]trainingSpotRef, uint64, bool) {

	if catalog == nil || bracket == trainingBracketNone || teamNumber == 0 {
		return nil, 0, false
	}
	processTrainingBoard.Lock()
	defer processTrainingBoard.Unlock()
	if processTrainingBoard.catalog != catalog || processTrainingBoard.bracket != bracket {
		return nil, 0, false
	}
	spots := processTrainingBoard.spots[teamNumber]
	if len(spots) == 0 {
		return nil, processTrainingBoard.revision, false
	}
	return spots, processTrainingBoard.revision, true
}

// trainingBoardRelease trả phần chỗ đứng của một PT về kho chung ngay, không đợi
// hết hạn đập nhịp.
func trainingBoardRelease(teamNumber uint16) {
	if teamNumber == 0 {
		return
	}
	processTrainingBoard.Lock()
	defer processTrainingBoard.Unlock()
	if _, exists := processTrainingBoard.teams[teamNumber]; !exists {
		return
	}
	delete(processTrainingBoard.teams, teamNumber)
	delete(processTrainingBoard.spots, teamNumber)
	if assignment := trainingAssignmentFor(processTrainingBoard.catalog,
		processTrainingBoard.bracket); assignment != nil {
		replanTrainingBoardLocked(assignment)
	}
}

// replanTrainingBoardLocked chia lại toàn bộ chỗ đứng cho tập PT đang luyện.
//
// Bốn luật, theo đúng thứ tự ưu tiên vận hành:
//
//  1. Bãi của PT BANG CHỦ là bất khả xâm phạm: cả ba chỗ đứng của bãi víp nhà nó
//     giữ nguyên, không ai được xé. Chỉ khi PT đó rời cuộc — hết hạn đập nhịp —
//     bãi mới trở lại kho chung cho PT còn online.
//  2. Mọi PT còn lại có đáy là MỘT chỗ đứng. Đây là điều kiện để không PT nào
//     phải đứng chờ: bãi hai và ba chỗ của trưởng lão hay bang viên đều xé nhỏ
//     được.
//  3. Phần dư nâng PT phó bang chủ và trưởng lão lên trước, tới trần ba chỗ.
//  4. Còn dư nữa thì rải đều cho mọi PT, mỗi vòng thêm một chỗ, vẫn trần ba.
//
// Giữ nguyên chỗ CŨ trước khi lấy chỗ mới, nên một PT vừa lên bãi chỉ lấy đi
// phần THỪA của PT đang đứng chứ không đẩy cả hạm đội đi lại.
func replanTrainingBoardLocked(assignment *trainingAssignment) {
	bracket := processTrainingBoard.bracket
	table := trainingGroundTables[bracket]
	if len(table) == 0 {
		processTrainingBoard.spots = make(map[uint16][]trainingSpotRef)
		return
	}

	teams := make([]trainingBoardTeam, 0, len(processTrainingBoard.teams))
	for _, team := range processTrainingBoard.teams {
		teams = append(teams, team)
	}
	sort.Slice(teams, func(a, b int) bool {
		if teams[a].rank.office != teams[b].rank.office {
			return teams[a].rank.office < teams[b].rank.office
		}
		if teams[a].rank.tongIndex != teams[b].rank.tongIndex {
			return teams[a].rank.tongIndex < teams[b].rank.tongIndex
		}
		return teams[a].rank.number < teams[b].rank.number
	})

	used := make(map[trainingSpotRef]struct{})
	planned := make(map[uint16][]trainingSpotRef, len(teams))
	quota := make(map[uint16]int, len(teams))
	totalSpots := 0
	for index := range table {
		totalSpots += len(table[index].Spots)
	}

	// Luật 1 — bãi bang chủ.
	for _, team := range teams {
		if team.rank.office != trainingRankMaster {
			continue
		}
		refs := trainingGroundSpotRefs(assignment.home[team.rank.number])
		if len(refs) == 0 {
			continue
		}
		planned[team.rank.number] = refs
		quota[team.rank.number] = len(refs)
		for _, ref := range refs {
			used[ref] = struct{}{}
		}
	}

	free := totalSpots - len(used)
	rest := make([]trainingBoardTeam, 0, len(teams))
	for _, team := range teams {
		if _, reserved := planned[team.rank.number]; reserved {
			continue
		}
		rest = append(rest, team)
	}

	// Luật 2 — đáy một chỗ đứng cho mỗi PT.
	for _, team := range rest {
		if free == 0 {
			break
		}
		quota[team.rank.number] = 1
		free--
	}
	// Luật 3 — nâng phó bang chủ và trưởng lão lên trần.
	for _, team := range rest {
		if free == 0 {
			break
		}
		if team.rank.office > trainingRankElder || quota[team.rank.number] == 0 {
			continue
		}
		add := trainingSpotsPerLeaderTeam - quota[team.rank.number]
		if add > free {
			add = free
		}
		quota[team.rank.number] += add
		free -= add
	}
	// Luật 4 — phần dư rải đều.
	for round := 0; round < trainingSpotsPerLeaderTeam && free > 0; round++ {
		for _, team := range rest {
			if free == 0 {
				break
			}
			current := quota[team.rank.number]
			if current == 0 || current >= trainingSpotsPerLeaderTeam {
				continue
			}
			quota[team.rank.number] = current + 1
			free--
		}
	}

	// Giữ chỗ cũ trước, rồi mới lấy chỗ mới.
	for _, phase := range []bool{true, false} {
		for _, team := range rest {
			number := team.rank.number
			want := quota[number]
			if want == 0 || len(planned[number]) >= want {
				continue
			}
			candidates := processTrainingBoard.spots[number]
			if !phase {
				candidates = trainingSpotPreference(assignment, bracket, team.rank)
			}
			mapID := int32(0)
			if len(planned[number]) > 0 {
				mapID, _, _ = trainingSpotPoint(planned[number][0])
			}
			for _, ref := range candidates {
				if len(planned[number]) >= want {
					break
				}
				id, _, ok := trainingSpotPoint(ref)
				if !ok || ref.Bracket != bracket {
					continue
				}
				if _, taken := used[ref]; taken {
					continue
				}
				// Cả PT phải nằm trên MỘT map: hai chỗ đứng khác map biến vòng
				// bãi thành vòng đi phù, không đánh được con quái nào.
				if mapID != 0 && id != mapID {
					continue
				}
				mapID = id
				used[ref] = struct{}{}
				planned[number] = append(planned[number], ref)
			}
		}
	}

	// Hết chỗ trống thì dùng chung bãi nhà. Hai PT đứng chung một chỗ vẫn đánh
	// được; không có chỗ nào thì cả PT đứng im, tệ hơn nhiều.
	for _, team := range rest {
		number := team.rank.number
		if len(planned[number]) > 0 {
			continue
		}
		if refs := trainingGroundSpotRefs(assignment.home[number]); len(refs) > 0 {
			planned[number] = refs[:1]
		}
	}

	processTrainingBoard.spots = planned
	processTrainingBoard.revision++
}

// trainingSpotPreference dựng thứ tự đi lấy chỗ đứng của một PT: bãi nhà trước,
// rồi bãi cùng bang, rồi mới tới bãi của bang khác. Trong mỗi nhóm thì xếp theo
// hạng bãi HỢP VỚI CHỨC VỤ — phó bang chủ và trưởng lão ưu tiên bãi víp, bang
// viên ưu tiên bãi trung bình rồi bãi lẻ — để bãi víp còn trống rơi vào tay
// người có chức trước.
func trainingSpotPreference(assignment *trainingAssignment, bracket trainingLevelBracket,
	rank trainingTeamRank) []trainingSpotRef {

	order := []trainingGroundTier{trainingGroundMedium, trainingGroundSingle, trainingGroundVIP}
	if rank.office <= trainingRankElder {
		order = []trainingGroundTier{trainingGroundVIP, trainingGroundMedium, trainingGroundSingle}
	}
	table := trainingGroundTables[bracket]
	all := make([]trainingGroundRef, 0, len(table))
	for index := range table {
		all = append(all, trainingGroundRef{Bracket: bracket, Index: uint16(index)})
	}
	var ownTong []trainingGroundRef
	if rank.tongIndex >= 0 && rank.tongIndex < len(assignment.byTong) {
		ownTong = assignment.byTong[rank.tongIndex]
	}

	seen := make(map[trainingGroundRef]struct{}, len(all))
	preference := make([]trainingSpotRef, 0, len(all)*2)
	push := func(ref trainingGroundRef) {
		if !ref.valid() {
			return
		}
		if _, exists := seen[ref]; exists {
			return
		}
		seen[ref] = struct{}{}
		preference = append(preference, trainingGroundSpotRefs(ref)...)
	}
	push(assignment.home[rank.number])
	for _, group := range [][]trainingGroundRef{ownTong, all} {
		for _, tier := range order {
			for _, ref := range group {
				if ground, ok := trainingGroundFor(ref); ok && ground.Tier == tier {
					push(ref)
				}
			}
		}
	}
	return preference
}
