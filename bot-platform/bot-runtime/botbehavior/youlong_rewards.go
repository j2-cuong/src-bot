package botbehavior

import (
	"fmt"
	"math/rand"

	"kiemthe/bot-platform/bot-runtime/gsscript"
)

// Bảng thưởng Mật Thất Du Long — bản của BOT, quay bên Go.
//
// Vì sao bảng nằm ở đây chứ không ở Lua: hoạt động Du Long thật đọc
// setting\event\youlongmibao\youlongmibao_rate.txt và chỉ quay khi người chơi
// đánh xong NPC trong phòng. Bot không vào phòng nữa, nên không có lượt quay
// nào của server để nhận; phần thưởng phải do phía Go tự quay rồi truyền lên.
// Lua chỉ cấp đúng bộ bốn số nhận được và phát đúng dòng thông báo nhận được —
// không có bảng thưởng nào viết trong Lua.
//
// Mã vật phẩm lấy nguyên từ youlongmibao_rate.txt (cột Id), không phải đoán:
//
//	18,1,553,1  Tiền Du Long          (Youlongmibao.ITEM_COIN)
//	18,1,114,5  Huyền Tinh cấp 5
//	18,1,114,6  Huyền Tinh có vật nứt (cấp 6)
//	18,1,114,7  Huyền Tinh thường (cấp 7)
//	18,1,114,8  Huyền Tinh có tì vết (cấp 8)
//	18,1,114,9  Huyền Tinh vô hạ (cấp 9)
//	18,1,114,10 Huyền Tinh hoàn mỹ (cấp 10)
//	18,1,464,1  Thái Vân Truy Nguyệt
//	18,1,465,1  Thương Hải Nguyệt Minh
//	18,1,525,1  Trứng Du Long         (Youlongmibao.ITEM_HAPPYEGG)
//	22,1,81,1   Hoà Thị Ngọc
//	1,12,11,4   Mã bài (Bôn Tiêu) — KHÔNG cấp con ngựa, xem youlongOutcomeHorse
type youlongOutcome struct {
	// key gom các lượt quay cùng kết quả lại thành MỘT lệnh cầu nối.
	key string
	// name là tên hiển thị trong thông báo, chép từ cột Name của bảng server.
	name string
	// weight là tỷ lệ phần trăm; tổng cả bảng đúng 100.
	weight int
	// reward là vật phẩm THẬT SỰ được cấp cho một lượt quay.
	reward gsscript.YoulongItemIdentity
	// count là số lượng cấp cho MỘT lượt quay.
	count int32
	// announce bật thông báo thế giới cho kết quả này.
	announce bool
}

var (
	youlongCoinItem = gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 553, Level: 1}

	// youlongHorseCoinPayout: Ngựa Bôn Tiêu đổi thẳng ra 100 Tiền Du Long —
	// đúng cột ChangeCoin của dòng "Mã bài (Bôn Tiêu)" trong
	// youlongmibao_rate.txt — nhưng thông báo vẫn báo trúng ngựa, đúng như yêu
	// cầu vận hành. Cấp con ngựa thật thì mỗi bot ôm một con mã bài vô dụng và
	// đầy túi sau vài ngày.
	youlongHorseCoinPayout = int32(100)
)

// youlongRewardTable là bảng quay của bot. Tổng trọng số phải bằng
// youlongWeightTotal; init() dưới đây bắt lỗi ngay lúc nạp gói nếu lệch.
//
// Một chú thích về con số 41: bảng vận hành ghi 40% cho Tiền Du Long ×3, còn
// mười một dòng kia cộng lại 59%. Một phần trăm dôi ra phải đi đâu đó, và chỗ
// đúng của nó là phần thưởng NỀN — dồn vào một dòng hiếm là tự nhân đôi tỷ lệ
// trúng của dòng đó.
var youlongRewardTable = []youlongOutcome{
	{key: "coin", name: "Tiền Du Long", weight: 41, reward: youlongCoinItem, count: 3},
	{key: "crystal5", name: "Huyền Tinh cấp 5", weight: 10,
		reward: gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 114, Level: 5}, count: 1},
	{key: "crystal6", name: "Huyền Tinh có vật nứt (cấp 6)", weight: 10,
		reward: gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 114, Level: 6}, count: 1},
	{key: "crystal7", name: "Huyền Tinh thường (cấp 7)", weight: 10,
		reward: gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 114, Level: 7}, count: 1},
	{key: "crystal8", name: "Huyền Tinh có tì vết (cấp 8)", weight: 10,
		reward: gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 114, Level: 8}, count: 1},
	{key: "crystal9", name: "Huyền Tinh vô hạ (cấp 9)", weight: 3,
		reward: gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 114, Level: 9},
		count:  1, announce: true},
	{key: "horse", name: "Ngựa Bôn Tiêu", weight: 3,
		reward: youlongCoinItem, count: youlongHorseCoinPayout, announce: true},
	{key: "mount_thaivan", name: "Thái Vân Truy Nguyệt", weight: 3,
		reward: gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 464, Level: 1}, count: 1},
	{key: "mount_thuonghai", name: "Thương Hải Nguyệt Minh", weight: 3,
		reward: gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 465, Level: 1}, count: 1},
	{key: "egg", name: "Trứng Du Long", weight: 5,
		reward: gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 525, Level: 1}, count: 1},
	{key: "crystal10", name: "Huyền Tinh hoàn mỹ (cấp 10)", weight: 1,
		reward: gsscript.YoulongItemIdentity{Genre: 18, Detail: 1, Particular: 114, Level: 10},
		count:  1, announce: true},
	{key: "hoathingoc", name: "Hoà Thị Ngọc", weight: 1,
		reward: gsscript.YoulongItemIdentity{Genre: 22, Detail: 1, Particular: 81, Level: 1},
		count:  1, announce: true},
}

const youlongWeightTotal = 100

func init() {
	total := 0
	for _, outcome := range youlongRewardTable {
		if outcome.weight <= 0 || outcome.count <= 0 || !outcome.reward.Valid() {
			panic(fmt.Sprintf("botbehavior: invalid Youlong outcome %q", outcome.key))
		}
		total += outcome.weight
	}
	if total != youlongWeightTotal {
		panic(fmt.Sprintf("botbehavior: Youlong reward weights sum to %d, want %d",
			total, youlongWeightTotal))
	}
}

// youlongBatchEntry là một dòng của lô đã quay: `runs` lượt cùng kết quả, gộp
// thành một lệnh cầu nối duy nhất.
type youlongBatchEntry struct {
	key      string
	name     string
	runs     int32
	reward   gsscript.YoulongItemIdentity
	count    int32
	announce bool
}

// rollYoulongBatch quay `runs` lượt rồi GỘP các lượt trùng kết quả lại.
//
// Vì sao phải gộp: cầu nối lệnh chạy ở 8 lệnh mỗi 3 giây cho cả hạm đội. Gửi
// từng lượt một thì 50 lượt của một nhân vật đã ăn hết ngân sách gần hai chục
// giây, nhân với 144 nhân vật là cả tiếng đồng hồ chỉ để phát thưởng. Gộp lại
// thì 50 lượt ra khoảng sáu bảy dòng, vì bảng chỉ có mười hai kết quả và một
// nửa số lượt rơi vào dòng nền.
//
// Thứ tự trả về theo đúng thứ tự bảng để lô nào cũng ổn định — hai nhân vật
// quay ra cùng tập kết quả sẽ gửi cùng thứ tự lệnh, dễ đọc log hơn nhiều.
func rollYoulongBatch(random *rand.Rand, runs int32) []youlongBatchEntry {
	if runs < 1 {
		return nil
	}
	counts := make([]int32, len(youlongRewardTable))
	for range runs {
		counts[pickYoulongOutcome(random)]++
	}
	entries := make([]youlongBatchEntry, 0, len(youlongRewardTable))
	for index, outcome := range youlongRewardTable {
		if counts[index] == 0 {
			continue
		}
		// TIỀN thì gộp được: cộng dồn Tiền Du Long của nhiều lượt vào một lệnh
		// không đổi ý nghĩa gì, và đó mới là chỗ tiết kiệm cầu nối thật sự
		// (dòng tiền chiếm 41% trọng số bảng).
		//
		// TRỪ dòng có thông báo thế giới. Luật "mỗi lượt may mắn một dòng
		// thông báo" ở nhánh vật phẩm bên dưới là luật của THÔNG BÁO, không
		// phải luật của vật phẩm — nhưng bản trước chỉ áp cho nhánh vật phẩm,
		// nên "Ngựa Bôn Tiêu" lọt lưới: nó announce=true mà lại trả thưởng bằng
		// Tiền Du Long (youlongHorseCoinPayout), nên rơi đúng vào nhánh gộp này.
		//
		// Hậu quả đo được trên log 25/08/2026, nhân vật DiệpKhai:
		//   YOULONG_RECEIPT action=FAST runs=2 granted=200
		//   intent=fast.20260825.36.18.horse.2
		// tức hai lượt trúng ngựa bị gộp thành một lệnh, và youlongNotice in ra
		// "Ngựa Bôn Tiêu x2" — đúng báo cáo "nhận bôn tiêu x2". Người chơi thật
		// không bao giờ thấy dòng đó: server thật bắn một NewsMsg cho mỗi lần
		// trúng. Một dòng thông báo tự tố cáo là bot thì tệ hơn là không có.
		//
		// Phần thưởng KHÔNG đổi: vẫn hai lượt, vẫn 200 Tiền Du Long, chỉ khác là
		// đi bằng hai lệnh và hai dòng thông báo riêng.
		if outcome.reward == youlongCoinItem && !outcome.announce {
			entries = append(entries, youlongBatchEntry{
				key: outcome.key, name: outcome.name, runs: counts[index],
				reward: outcome.reward, count: outcome.count * counts[index],
				announce: outcome.announce,
			})
			continue
		}
		// VẬT PHẨM — và mọi dòng CÓ THÔNG BÁO — thì mỗi lượt một dòng.
		//
		// Gộp lại vẫn đúng về kinh tế — bot_youlong.lua trừ nRuns lượt cho
		// nCount món, nên hai lượt trúng thì mất hai lượt và nhận hai viên. Cái
		// hỏng là ở CHỖ NHÌN THẤY: hai lượt trúng Huyền Tinh cấp 9 gộp thành
		// một lệnh count=2 và MỘT dòng thông báo thế giới, đọc lên thành "một
		// lượt ra hai viên" — thứ không bao giờ xảy ra với người chơi thật.
		//
		// Mà dòng thông báo đó tồn tại chính là để người chơi thật tin đây là
		// người. Nó tự tố cáo thì thà đừng có.
		for range counts[index] {
			entries = append(entries, youlongBatchEntry{
				key: outcome.key, name: outcome.name, runs: 1,
				reward: outcome.reward, count: outcome.count,
				announce: outcome.announce,
			})
		}
	}
	return entries
}

func pickYoulongOutcome(random *rand.Rand) int {
	roll := 0
	if random != nil {
		roll = random.Intn(youlongWeightTotal)
	}
	for index, outcome := range youlongRewardTable {
		if roll < outcome.weight {
			return index
		}
		roll -= outcome.weight
	}
	return 0
}

// youlongNotice dựng dòng thông báo thế giới. Toàn bộ chữ nằm ở Go; Lua chỉ
// nhận chuỗi này rồi gọi KDialog.NewsMsg đúng một lần.
func youlongNotice(role string, entry youlongBatchEntry) string {
	if !entry.announce {
		return ""
	}
	quantity := ""
	if entry.runs > 1 {
		quantity = fmt.Sprintf(" x%d", entry.runs)
	}
	return fmt.Sprintf("[<color=yellow>%s<color>] trong mật thất Du Long nhận được: "+
		"<color=yellow>%s%s<color>, thật may mắn.", role, entry.name, quantity)
}
