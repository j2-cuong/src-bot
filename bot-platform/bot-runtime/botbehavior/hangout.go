package botbehavior

// hangoutSpot là một điểm tụ tập quanh NPC tiệm/dịch vụ trong thành thị.
type hangoutSpot struct {
	// Name chỉ để ghi log, không dùng để so khớp.
	Name string
	X, Y int32
}

// hangoutMaps liệt kê điểm tụ tập ở MỌI map thành thị và tân thủ thôn của
// server: bảy map MapType=city trong $GS\setting\map\maplist.txt (Phượng
// Tường, Biện Kinh, Tương Dương, Dương Châu, Thành Đô, Đại Lý, Lâm An) CỘNG
// tám map MapType=village (Vân Trung Trấn, Long Môn Trấn, Vĩnh Lạc Trấn, Đạo
// Hương Thôn, Giang Tân Thôn, Thạch Cổ Trấn, Long Tuyền Thôn, Ba Lăng Huyện) —
// đã kiểm cả 8 map village đều có đủ bộ NPC tiệm giống hệt bên city. Map không
// có trong bảng này (chiến trường, phó bản, nhiệm vụ...) vẫn đi lang thang
// ngẫu nhiên như cũ.
//
// Toạ độ lấy trực tiếp từ $GS\setting\map\map_info\<res>\info.txt. Nhận diện
// đúng NPC theo ClassName trong $GS\setting\npc\npc.txt — KHÔNG theo tên hiển
// thị, vì cùng một ClassName mang tên nhân vật khác nhau tuỳ map (ví dụ
// "zahuopulaoban" hiện là "Bất Động Tiên Sinh" ở phần lớn map, "Chủ Tiệm Tạp
// Hóa" ở vài map khác) trong khi TemplateId + ClassName giữ cố định:
//
//	zahuopulaoban    Tạp Hóa (tiệm đồ tạp hoá)   template 3565
//	bingqipulaoban   Binh Khí (tiệm vũ khí)      template 3561
//	jiuloulaoban     Tửu Lầu (quán rượu)         template 3566
//	wupinbaoguanren  Thủ Khố (giữ đồ)            template 2599
//	liguan           Lễ Quan (hôn phối)          template 2601
//	yeliandashi      Dã Luyện Đại Sư (cường hoá) template 3574
//
// "Bao Vạn Đồng" (tiệm cầm đồ, template 3573) khớp theo TÊN vì ClassName của
// nó ("seasonnpc") dùng chung cho nhiều NPC sự kiện khác, không đủ riêng biệt
// để lọc theo lớp.
//
// KHÔNG có "tiệm thuốc" (thầy thuốc/dược điếm) riêng trong dữ liệu server —
// game này gộp việc bán thuốc vào Tạp Hóa.
var hangoutMaps = map[int32][]hangoutSpot{
	24: { // Phượng Tường Phủ (fengxiangfu) — city
		{"Binh Khí", 55264, 111648},
		{"Tạp Hóa", 57632, 110816},
		{"Tửu Lầu", 58784, 110496},
		{"Bao Vạn Đồng", 57376, 112832},
		{"Dã Luyện Đại Sư", 54784, 105696},
		{"Dã Luyện Đại Sư", 56064, 112768},
		{"Lễ Quan", 55040, 112640},
		{"Thủ Khố", 62656, 113824},
		{"Thủ Khố", 54912, 114144},
		{"Thủ Khố", 53248, 107264},
		{"Thủ Khố", 61376, 107168},
		{"Thủ Khố", 56768, 112992},
	},
	23: { // Biện Kinh Phủ (bianjingfu) — city
		{"Binh Khí", 50272, 98336},
		{"Tạp Hóa", 51232, 98752},
		{"Tửu Lầu", 51488, 99392},
		{"Bao Vạn Đồng", 50304, 99200},
		{"Dã Luyện Đại Sư", 49056, 95296},
		{"Lễ Quan", 52864, 97184},
		{"Thủ Khố", 47232, 101440},
		{"Thủ Khố", 48320, 96416},
		{"Thủ Khố", 49984, 94752},
		{"Thủ Khố", 52320, 101952},
	},
	25: { // Tương Dương Phủ (xiangyangfu) — city
		{"Binh Khí", 51008, 100448},
		{"Tạp Hóa", 52992, 100064},
		{"Tửu Lầu", 53696, 100896},
		{"Bao Vạn Đồng", 53536, 102944},
		{"Dã Luyện Đại Sư", 49344, 105888},
		{"Lễ Quan", 52704, 97632},
		{"Thủ Khố", 52320, 101280},
		{"Thủ Khố", 54912, 104032},
		{"Thủ Khố", 48992, 102752},
		{"Thủ Khố", 48608, 95648},
		{"Thủ Khố", 55936, 96960},
	},
	26: { // Dương Châu Phủ (yangzhoufu) — city
		{"Binh Khí", 49888, 101280},
		{"Tạp Hóa", 51584, 101792},
		{"Tửu Lầu", 51872, 102592},
		{"Bao Vạn Đồng", 50912, 102368},
		{"Dã Luyện Đại Sư", 47648, 101504},
		{"Lễ Quan", 53696, 101568},
		{"Thủ Khố", 51776, 100480},
		{"Thủ Khố", 51904, 107328},
		{"Thủ Khố", 47584, 105024},
		{"Thủ Khố", 47968, 100224},
	},
	27: { // Thành Đô Phủ (chengdufu) — city
		{"Binh Khí", 50656, 102048},
		{"Tạp Hóa", 52416, 102272},
		{"Tửu Lầu", 52640, 102912},
		{"Bao Vạn Đồng", 51872, 103072},
		{"Dã Luyện Đại Sư", 47968, 103072},
		{"Lễ Quan", 51360, 106400},
		{"Thủ Khố", 53728, 103872},
		{"Thủ Khố", 50624, 106688},
		{"Thủ Khố", 49216, 100256},
		{"Thủ Khố", 53600, 100704},
	},
	28: { // Đại Lý Phủ (dalifu) — city
		{"Binh Khí", 46688, 105408},
		{"Tạp Hóa", 48992, 104320},
		{"Tửu Lầu", 50432, 104832},
		{"Bao Vạn Đồng", 49408, 105152},
		{"Dã Luyện Đại Sư", 49600, 106752},
		{"Lễ Quan", 51232, 104448},
		{"Thủ Khố", 46048, 104320},
		{"Thủ Khố", 46016, 107232},
		{"Thủ Khố", 51328, 107104},
		{"Thủ Khố", 52256, 102432},
	},
	29: { // Lâm An Phủ (linanfu) — city
		{"Binh Khí", 50848, 125344},
		{"Tạp Hóa", 53600, 127072},
		{"Tửu Lầu", 54816, 128224},
		{"Bao Vạn Đồng", 52320, 126304},
		{"Dã Luyện Đại Sư", 50592, 129472},
		{"Lễ Quan", 53696, 122528},
		{"Thủ Khố", 56960, 122592},
		{"Thủ Khố", 54592, 130720},
		{"Thủ Khố", 49376, 131872},
		{"Thủ Khố", 51136, 126528},
	},
	1: { // Vân Trung Trấn (yunzhongzhen) — village
		{"Binh Khí", 42688, 98976},
		{"Tạp Hóa", 45184, 98656},
		{"Tửu Lầu", 44992, 99072},
		{"Bao Vạn Đồng", 44928, 100992},
		{"Dã Luyện Đại Sư", 49824, 100800},
		{"Lễ Quan", 43232, 97632},
		{"Thủ Khố", 43840, 98976},
		{"Thủ Khố", 49824, 103808},
		{"Thủ Khố", 44928, 96608},
	},
	2: { // Long Môn Trấn (longmenzhen) — village
		{"Binh Khí", 55936, 112960},
		{"Tạp Hóa", 57280, 113344},
		{"Tửu Lầu", 57888, 112224},
		{"Bao Vạn Đồng", 56032, 114816},
		{"Dã Luyện Đại Sư", 58528, 110336},
		{"Lễ Quan", 56352, 110912},
		{"Thủ Khố", 53888, 107648},
		{"Thủ Khố", 54560, 115392},
		{"Thủ Khố", 55776, 113920},
	},
	3: { // Vĩnh Lạc Trấn (yonglezhen) — village
		{"Binh Khí", 53504, 99968},
		{"Tạp Hóa", 51520, 104544},
		{"Tửu Lầu", 51264, 104224},
		{"Bao Vạn Đồng", 52448, 101568},
		{"Dã Luyện Đại Sư", 52384, 100672},
		{"Lễ Quan", 53088, 103904},
		{"Thủ Khố", 54400, 106400},
		{"Thủ Khố", 50624, 100736},
		{"Thủ Khố", 56928, 102080},
	},
	4: { // Đạo Hương Thôn (daoxiangcun) — village
		{"Binh Khí", 49280, 102560},
		{"Tạp Hóa", 52480, 102016},
		{"Tửu Lầu", 52992, 102272},
		{"Bao Vạn Đồng", 51296, 102656},
		{"Dã Luyện Đại Sư", 49344, 105440},
		{"Lễ Quan", 53088, 103776},
		{"Thủ Khố", 51968, 105728},
		{"Thủ Khố", 50592, 101600},
	},
	5: { // Giang Tân Thôn (jiangjincun) — village
		{"Binh Khí", 50240, 99968},
		{"Tạp Hóa", 51936, 99072},
		{"Tửu Lầu", 50976, 100832},
		{"Bao Vạn Đồng", 52384, 99136},
		{"Dã Luyện Đại Sư", 53792, 98880},
		{"Lễ Quan", 51328, 96640},
		{"Thủ Khố", 51808, 100736},
		{"Thủ Khố", 50208, 97152},
	},
	6: { // Thạch Cổ Trấn (shiguzhen) — village
		{"Binh Khí", 47904, 100640},
		{"Tạp Hóa", 51328, 97952},
		{"Tửu Lầu", 52576, 99072},
		{"Bao Vạn Đồng", 47552, 102912},
		{"Dã Luyện Đại Sư", 47232, 100768},
		{"Lễ Quan", 45184, 98688},
		{"Thủ Khố", 49088, 104704},
		{"Thủ Khố", 50528, 99488},
		{"Thủ Khố", 54016, 95904},
	},
	7: { // Long Tuyền Thôn (longquancun) — village
		{"Binh Khí", 47936, 103968},
		{"Tạp Hóa", 49408, 103168},
		{"Tửu Lầu", 49888, 103168},
		{"Bao Vạn Đồng", 50912, 105472},
		{"Dã Luyện Đại Sư", 50112, 108864},
		{"Lễ Quan", 51648, 104096},
		{"Thủ Khố", 49696, 104128},
		{"Thủ Khố", 50944, 107136},
		{"Thủ Khố", 47808, 105504},
	},
	8: { // Ba Lăng Huyện (balingxian) — village
		{"Binh Khí", 55584, 107360},
		{"Tạp Hóa", 53728, 108352},
		{"Tửu Lầu", 56800, 108928},
		{"Bao Vạn Đồng", 56864, 107744},
		{"Dã Luyện Đại Sư", 54432, 104544},
		{"Lễ Quan", 53024, 107264},
		{"Thủ Khố", 54912, 107968},
		{"Thủ Khố", 52192, 104224},
		{"Thủ Khố", 56832, 111456},
	},
}

// hangoutSpotsFor trả về điểm tụ tập của một map, nil nếu map không phải
// thành thị hay tân thủ thôn đã biết.
func hangoutSpotsFor(mapID int32) []hangoutSpot {
	return hangoutMaps[mapID]
}
