package main

import (
	"fmt"
	"sort"
	"strings"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/accountvault"
	"kiemthe/bot-platform/bot-runtime/adminapi"
)

// Gọi bot theo PT, chia đều giữa các BANG ĐỐI ĐỊCH.
//
// Vấn đề của cách chọn cũ: StartTeams lấy N PT có số nhỏ nhất theo thứ tự
// TeamNumber. Catalog rải vòng qua sáu bang theo đúng thứ tự đó, nên "gọi 24 PT"
// lấy đúng 4 PT mỗi bang — nghe thì cân, nhưng nó cân TRÊN TOÀN BỘ SÁU BANG.
// Ở quy mô nhỏ, sáu bang mỗi bang vài PT thì không bang nào đủ tộc để lập, và
// không có cặp bang nào đủ quân để đối đầu.
//
// Yêu cầu vận hành (19/08/2026) là chia theo SỐ BANG, và số bang tăng theo quy
// mô lô gọi:
//
//	  < 180 người  -> 2 bang
//	180..299 người -> 3 bang
//	300..599 người -> 5 bang
//	  >= 600 người -> toàn bộ bang trong catalog
//
// Trong số bang đã chọn thì chia đều theo ĐƠN VỊ PT, không theo đầu người: mọi
// hoạt động đều chạy theo tổ đội, nên "bang A 6 PT, bang B 7 PT" mới là cân,
// còn cân theo đầu người thì một PT thiếu chỗ sẽ bị cắt dở.
//
// Thứ tự trong từng bang: PT của BANG CHỦ trước, rồi PT của các tộc trưởng khác
// theo chức vụ (phó bang chủ, trưởng lão), cuối cùng mới tới PT thường. Nghi
// thức lập tộc và lập bang đều bắt đầu từ tộc trưởng; gọi thành viên lên trước
// tộc trưởng chỉ tạo ra một đám người không có nhà.
// Số bang LUÔN LÀ SỐ CHẴN, và đó là cả điểm mấu chốt.
//
// Catalog rải PT xen kẽ hai phe (PT001 Tống, PT002 Kim, PT003 Tống, ...) nên
// orderedTongs lấy N bang đầu là được N/2 bang mỗi phe — nhưng CHỈ KHI N chẵn.
// Bảng cũ có mốc 3 và 5 bang, và một số lẻ thì không có cách nào chia đôi:
// mốc 5 bang cho ra 3 Tống + 2 Kim.
//
// Đo trên log 30/08/2026, lô 300 nhân vật rơi đúng vào mốc 5 bang cũ:
// ThiênMinh/TrườngVân/VânMộng (Tống) + HắcMinh/XíchDiễm (Kim) = 180 Tống so với
// 120 Kim, lệch 60 người. Bang BắcMạc bị loại nguyên bang, kéo theo cả 4 tộc
// của nó không lập được — statusKinServer.txt lúc 19:23:11 ghi "Toc CHUA LAP:
// 4", "Toc CHUA VAO BANG: 4", cả bốn đều mang lý do leader_not_in_fleet và
// "Roster server : 0 nguoi".
//
// Mốc mới do vận hành chốt (30/08/2026): 1–90 hai bang, 91–300 bốn bang,
// 301–600 sáu bang. Cả ba đều chẵn, nên hai phe luôn bằng nhau về SỐ BANG, và
// phép chia round-robin theo đơn vị PT ở selectBalancedTeamsWhere giữ chênh
// lệch đầu người không quá một PT.
const (
	// balancedTongTwoMax là trần đầu người của mốc hai bang.
	balancedTongTwoMax = 90
	// balancedTongFourMax là trần đầu người của mốc bốn bang.
	balancedTongFourMax = 300
	// balancedTongSixMax là trần đầu người của mốc sáu bang.
	balancedTongSixMax = 600

	balancedTongTwo  = 2
	balancedTongFour = 4
	balancedTongSix  = 6

	// minimumTongHeadcount là đầu người TỐI THIỂU để một bang thành hình: 4 tộc
	// × 1 PT, mỗi PT 6 người, và PT đó phải chứa tộc trưởng thì tộc mới lập
	// được. Gọi một bang mỏng hơn mức này thì nó có người mà không có tộc.
	minimumTongHeadcount = 4 * configuredTeamSize

	// maxConfiguredTeams là trần số PT một lệnh được phép gọi. Bằng đúng số PT
	// lớn nhất catalog đang có, nên nó không cắt một yêu cầu hợp lệ nào.
	maxConfiguredTeams = 160
	// maxConfiguredBots là trần đầu người tương ứng.
	maxConfiguredBots = maxConfiguredTeams * configuredTeamSize
)

// tongsForHeadcount trả về số bang phải dùng cho một lô có ngần này đầu người.
//
// available là số bang thật sự có trong catalog; kết quả không bao giờ vượt nó.
func tongsForHeadcount(headcount, available int) int {
	if available <= 0 {
		return 0
	}
	want := 0
	switch {
	case headcount <= balancedTongTwoMax:
		want = balancedTongTwo
	case headcount <= balancedTongFourMax:
		want = balancedTongFour
	case headcount <= balancedTongSixMax:
		want = balancedTongSix
	default:
		want = available
	}
	if want > available {
		want = available
	}
	// Không mở nhiều bang hơn số bang NUÔI ĐỦ được. Chia lô cho 24 lấy phần
	// nguyên: đó là số bang có thể dựng đủ 4 tộc. Mở thừa thì mọi bang đều
	// mỏng và không bang nào lập xong tộc.
	//
	// Sàn là hai bang: dưới 48 người thì không đủ nuôi hai bang đầy, nhưng một
	// bang duy nhất nghĩa là không có phe đối địch — mà đối kháng hai phe mới
	// là thứ lô bot này sinh ra để thử.
	if fundable := headcount / minimumTongHeadcount; fundable < want {
		want = fundable
	}
	if want < balancedTongTwo && available >= balancedTongTwo {
		want = balancedTongTwo
	}
	// Cắt xuống số CHẴN gần nhất: một bang lẻ không chia được cho hai phe, và
	// gọi thừa nửa cặp thì phe kia không có đối thủ. Thà ít bang mà cân.
	if want%2 == 1 && want > 1 {
		want--
	}
	if want < 1 {
		want = 1
	}
	return want
}

// balancedTeamSelection là kết quả một lần chọn, giữ lại đủ số liệu để log.
type balancedTeamSelection struct {
	accounts []accountvault.Account
	// tongOrder là tên bang theo đúng thứ tự đã chia.
	tongOrder []string
	// teamsPerTong đếm số PT đã lấy của từng bang.
	teamsPerTong map[string]int
	// leaderTeams đếm số PT có tộc trưởng/bang chủ trong lô.
	leaderTeams int
	// skippedPartial là số PT trong catalog không đủ configuredTeamSize người.
	skippedPartial int
}

func (selection balancedTeamSelection) teamCount() int {
	return len(selection.accounts) / configuredTeamSize
}

// balancedTeamSummary dựng chuỗi "bang=sốPT" theo đúng thứ tự đã chia.
func (selection balancedTeamSelection) summary() string {
	parts := make([]string, 0, len(selection.tongOrder))
	for _, tong := range selection.tongOrder {
		parts = append(parts, fmt.Sprintf("%s=%d", tong, selection.teamsPerTong[tong]))
	}
	return strings.Join(parts, ",")
}

// teamBucket là một PT hoàn chỉnh đã sắp theo vị trí trong PT.
type teamBucket struct {
	number  uint16
	tong    string
	kin     string
	members []accountvault.Account
	// leaderOffice là chức vụ bang của tộc trưởng đứng trong PT này; 0 nghĩa là
	// PT thường. Dùng để xếp PT bang chủ lên đầu.
	leaderOffice accounts.TongOffice
	isLeaderTeam bool
}

// collectTeamBuckets gom catalog thành các PT hoàn chỉnh.
//
// PT thiếu người là lỗi cấu hình chứ không phải thứ để lặng lẽ bù bằng PT khác,
// nhưng cũng không nên chặn cả lệnh gọi — đếm rồi báo qua log, đúng như
// StartTeams vẫn làm.
func collectTeamBuckets(metadata []accountvault.Account) ([]teamBucket, int) {
	byTeam := make(map[uint16][]accountvault.Account, len(metadata))
	for _, account := range metadata {
		if account.TeamNumber == 0 {
			continue
		}
		byTeam[account.TeamNumber] = append(byTeam[account.TeamNumber], account)
	}
	numbers := make([]uint16, 0, len(byTeam))
	for number := range byTeam {
		numbers = append(numbers, number)
	}
	sort.Slice(numbers, func(left, right int) bool { return numbers[left] < numbers[right] })

	buckets := make([]teamBucket, 0, len(numbers))
	skippedPartial := 0
	for _, number := range numbers {
		members := byTeam[number]
		if len(members) != configuredTeamSize {
			skippedPartial++
			continue
		}
		sort.Slice(members, func(left, right int) bool {
			return members[left].TeamPosition < members[right].TeamPosition
		})
		bucket := teamBucket{number: number, tong: strings.TrimSpace(members[0].TongName),
			kin: strings.TrimSpace(members[0].KinName), members: members}
		for _, member := range members {
			if !isBotKinOrTongLeader(member) {
				continue
			}
			bucket.isLeaderTeam = true
			if member.KinLeaderOffice > bucket.leaderOffice {
				bucket.leaderOffice = member.KinLeaderOffice
			}
		}
		buckets = append(buckets, bucket)
	}
	return buckets, skippedPartial
}

// orderedTongs xếp các bang theo PT có số nhỏ nhất của mỗi bang.
//
// Thứ tự này KHÔNG tuỳ tiện: catalog rải PT vòng qua sáu bang theo phe (PT001
// Tống, PT002 Kim, PT003 Tống, ...), nên lấy N bang đầu theo thứ tự này luôn
// cho ra một tập XEN KẼ HAI PHE — đúng thứ cần cho "bang đối địch". Hai bang là
// 1 Tống + 1 Kim, ba bang là 2 + 1, năm bang là 3 + 2.
func orderedTongs(buckets []teamBucket) []string {
	first := make(map[string]uint16, 8)
	for _, bucket := range buckets {
		if bucket.tong == "" {
			continue
		}
		if existing, seen := first[bucket.tong]; !seen || bucket.number < existing {
			first[bucket.tong] = bucket.number
		}
	}
	names := make([]string, 0, len(first))
	for name := range first {
		names = append(names, name)
	}
	sort.Slice(names, func(left, right int) bool {
		if first[names[left]] != first[names[right]] {
			return first[names[left]] < first[names[right]]
		}
		return strings.ToLower(names[left]) < strings.ToLower(names[right])
	})
	return names
}

// orderTeamsWithinTong xếp PT trong MỘT bang: bang chủ trước, rồi tộc trưởng
// theo chức vụ giảm dần, sau đó PT thường RẢI VÒNG QUA CÁC TỘC.
//
// Hai đoạn, hai mục đích khác nhau:
//
//	Đoạn đầu — các PT có tộc trưởng/bang chủ — phải đứng trước vì nghi thức lập
//	tộc và lập bang đều bắt đầu từ tộc trưởng. Gọi tộc viên trước tộc trưởng chỉ
//	tạo ra một đám người không có nhà.
//
//	Đoạn sau — phần lẻ — phải rải VÒNG QUA TỘC chứ không xếp theo số PT. Xếp
//	theo số thì mười PT thừa của một bang có thể rơi hết vào một hai tộc, trong
//	khi tộc còn lại chỉ có đúng PT của tộc trưởng. Rải vòng thì chênh lệch giữa
//	hai tộc trong cùng một bang không bao giờ quá một PT.
func orderTeamsWithinTong(buckets []teamBucket) []teamBucket {
	ordered := append([]teamBucket(nil), buckets...)
	sort.SliceStable(ordered, func(left, right int) bool {
		if ordered[left].isLeaderTeam != ordered[right].isLeaderTeam {
			return ordered[left].isLeaderTeam
		}
		if ordered[left].leaderOffice != ordered[right].leaderOffice {
			return ordered[left].leaderOffice > ordered[right].leaderOffice
		}
		return ordered[left].number < ordered[right].number
	})
	leaders := 0
	for leaders < len(ordered) && ordered[leaders].isLeaderTeam {
		leaders++
	}
	return append(ordered[:leaders:leaders], roundRobinByKin(ordered[leaders:])...)
}

// roundRobinByKin rải một danh sách PT vòng qua các tộc, giữ nguyên thứ tự bên
// trong mỗi tộc. Thứ tự tộc lấy theo PT nhỏ nhất của tộc đó nên kết quả ổn định.
func roundRobinByKin(buckets []teamBucket) []teamBucket {
	if len(buckets) < 2 {
		return buckets
	}
	order := make([]string, 0, 8)
	byKin := make(map[string][]teamBucket, 8)
	for _, bucket := range buckets {
		kin := strings.TrimSpace(bucket.kin)
		if _, seen := byKin[kin]; !seen {
			order = append(order, kin)
		}
		byKin[kin] = append(byKin[kin], bucket)
	}
	result := make([]teamBucket, 0, len(buckets))
	for len(result) < len(buckets) {
		progressed := false
		for _, kin := range order {
			queue := byKin[kin]
			if len(queue) == 0 {
				continue
			}
			result = append(result, queue[0])
			byKin[kin] = queue[1:]
			progressed = true
		}
		if !progressed {
			break
		}
	}
	return result
}

// selectBalancedTeams chọn đúng teams PT, chia đều giữa các bang đã chọn.
//
// Chia bằng vòng tròn (round-robin) chứ không bằng phép chia lấy phần: vòng tròn
// bảo đảm chênh lệch giữa hai bang KHÔNG BAO GIỜ quá 1 PT ở mọi số lượng, kể cả
// khi một bang cạn PT trước và phần còn lại phải dồn sang bang khác.
func selectBalancedTeams(metadata []accountvault.Account, teams int) (balancedTeamSelection, error) {
	return selectBalancedTeamsWhere(metadata, teams, nil)
}

// selectBalancedTeamsWhere là selectBalancedTeams có thêm bộ lọc PT.
//
// keep khác nil thì chỉ những PT thoả mới được đưa vào vòng chia. Dùng cho "gọi
// thêm bot": PT đã online hết thì gọi lại không thêm được ai, nhưng phép chia
// bang và thứ tự ưu tiên tộc trưởng vẫn phải giữ nguyên.
func selectBalancedTeamsWhere(metadata []accountvault.Account, teams int,
	keep func(teamBucket) bool) (balancedTeamSelection, error) {

	if teams < 1 || teams > maxConfiguredTeams {
		return balancedTeamSelection{}, fmt.Errorf("%w: số PT phải trong khoảng 1..%d",
			adminapi.ErrConflict, maxConfiguredTeams)
	}
	buckets, skippedPartial := collectTeamBuckets(metadata)
	if keep != nil {
		filtered := make([]teamBucket, 0, len(buckets))
		for _, bucket := range buckets {
			if keep(bucket) {
				filtered = append(filtered, bucket)
			}
		}
		buckets = filtered
	}
	if len(buckets) == 0 {
		return balancedTeamSelection{}, fmt.Errorf("%w: catalog không có PT nào đủ %d người",
			adminapi.ErrConflict, configuredTeamSize)
	}
	if teams > len(buckets) {
		return balancedTeamSelection{}, fmt.Errorf("%w: catalog chỉ có %d PT đủ %d người, cần %d",
			adminapi.ErrConflict, len(buckets), configuredTeamSize, teams)
	}

	byTong := make(map[string][]teamBucket, 8)
	for _, bucket := range buckets {
		byTong[bucket.tong] = append(byTong[bucket.tong], bucket)
	}
	available := orderedTongs(buckets)
	wanted := tongsForHeadcount(teams*configuredTeamSize, len(available))
	chosen := available[:wanted]

	// Nếu các bang đã chọn không đủ PT cho số yêu cầu thì mở thêm bang theo đúng
	// thứ tự xen kẽ phe, thay vì cắt lô hoặc dồn lệch hẳn về một bang.
	capacity := 0
	for _, tong := range chosen {
		capacity += len(byTong[tong])
	}
	for capacity < teams && wanted < len(available) {
		wanted++
		chosen = available[:wanted]
		capacity = 0
		for _, tong := range chosen {
			capacity += len(byTong[tong])
		}
	}
	if capacity < teams {
		return balancedTeamSelection{}, fmt.Errorf("%w: các bang khả dụng chỉ có %d PT đủ người, cần %d",
			adminapi.ErrConflict, capacity, teams)
	}

	queues := make([][]teamBucket, len(chosen))
	for index, tong := range chosen {
		queues[index] = orderTeamsWithinTong(byTong[tong])
	}
	cursors := make([]int, len(chosen))

	selection := balancedTeamSelection{
		tongOrder:      append([]string(nil), chosen...),
		teamsPerTong:   make(map[string]int, len(chosen)),
		skippedPartial: skippedPartial,
	}
	selection.accounts = make([]accountvault.Account, 0, teams*configuredTeamSize)
	for taken := 0; taken < teams; {
		progressed := false
		for index := range queues {
			if taken >= teams {
				break
			}
			if cursors[index] >= len(queues[index]) {
				continue
			}
			bucket := queues[index][cursors[index]]
			cursors[index]++
			selection.accounts = append(selection.accounts, bucket.members...)
			selection.teamsPerTong[chosen[index]]++
			if bucket.isLeaderTeam {
				selection.leaderTeams++
			}
			taken++
			progressed = true
		}
		if !progressed {
			break
		}
	}
	if selection.teamCount() != teams {
		return balancedTeamSelection{}, fmt.Errorf("%w: chỉ gom được %d/%d PT",
			adminapi.ErrConflict, selection.teamCount(), teams)
	}
	if !uniqueSelectedAccounts(selection.accounts) {
		return balancedTeamSelection{}, fmt.Errorf("%w: lô PT chọn ra có tài khoản trùng",
			adminapi.ErrConflict)
	}
	return selection, nil
}

// teamsForBotCount đổi "số bot admin điền" thành số PT, LÀM TRÒN LÊN.
//
// Làm tròn lên chứ không xuống: gọi 100 bot mà trả về 16 PT (96 người) là thiếu
// so với ý định, còn 17 PT (102 người) chỉ dư sáu chỗ. Cắt giữa PT thì không
// bao giờ được phép — bốn con lẻ của PT thứ 17 không ghép thành đội được.
func teamsForBotCount(count int) (int, error) {
	if count < 1 || count > maxConfiguredBots {
		return 0, fmt.Errorf("%w: số bot phải trong khoảng 1..%d",
			adminapi.ErrConflict, maxConfiguredBots)
	}
	return (count + configuredTeamSize - 1) / configuredTeamSize, nil
}
