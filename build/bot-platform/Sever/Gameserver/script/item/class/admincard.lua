-- GM专用卡

local tbAdminCard	= Item:GetClass("admincard");

tbAdminCard.MAX_RECENTPLAYER	= 15;

tbAdminCard.BOT_AI_ADMIN_ROLES = {
	["Administrator"] = 1,
	["GameMaster"] = 1,
};


function tbAdminCard:OnUse()
DoScript("\\script\\item\\class\\admincard.lua");
DoScript("\\script\\item\\class\\chuansongfu.lua");
	local nIsHide	= GM.tbGMRole:IsHide();
	
	local tbOpt = {
		{"<color=red>Nhập số liệu<color>", self.OnDialog_Lua, self},
		{"<bclr=red><color=yellow>Thử Nghiệm Alphatest<color><bclr>",SpecialEvent.NewTest.OnDialog,SpecialEvent.NewTest};
		{"Chức năng Admin", self.OnDialog_Admin, self},
		{"Chức năng GM", self.OnDialog_GM, self},
		{"Tẩy Tủy", self.OnDialog_taytuy, self},
		{"Đến Đảo Tẩy Tủy", self.OnDialog_gotaytuy, self},
		{"Sự Kiện", self.CacSuKien, self},
		{"Khai Mở Tống Kim", self.KhaiMoTongKim, self},
		{"Ta chưa cần"},
	};
	if self:IsBotAIAdmin() == 1 then
		table.insert(tbOpt, 1, {"<color=yellow>Điều khiển Bot AI<color>", self.OnDialog_BotAI, self});
	end
	
	Dialog:Say("\n  Các bạn vất vã rồi!<pic=28>\n\n     Vì nhân dân phục vụ<pic=98><pic=98><pic=98>", tbOpt);
	
	return 0;
end;

function tbAdminCard:IsBotAIAdmin()
	if not me or not me.szName then
		return 0;
	end
	return self.BOT_AI_ADMIN_ROLES[me.szName] or 0;
end

function tbAdminCard:OnDialog_BotAI()
	if self:IsBotAIAdmin() ~= 1 then
		me.Msg("Bạn không có quyền điều khiển Bot AI.");
		return 0;
	end
	local tbOpt = {
		{"Gọi 10 Bot", self.QueueBotAIBatch, self, 10},
		{"Gọi 20 Bot", self.QueueBotAIBatch, self, 20},
		{"Gọi 100 Bot", self.QueueBotAIBatch, self, 100},
		{"Gọi 200 Bot", self.QueueBotAIBatch, self, 200},
		{"<color=red>Gọi Toàn Bộ Bot<color>", self.QueueBotAIAll, self},
		{"Gọi Bot theo nick tài khoản", self.AskBotAIAccount, self},
		{"Gọi Bot theo tên nhân vật", self.AskBotAIRole, self},
		{"Thao tác với Team", self.OnDialog_BotAITeam, self},
		{"Danh sách Tộc/Bang", self.OnDialog_BotAIKinList, self},
		{"Ta chỉ xem qua thôi..."},
	};
	Dialog:Say("Điều khiển Bot AI", tbOpt);
end

-- OnDialog_BotAITeam lists every configured bot team. The Go coordinator writes
-- actual server roster state to "\bot-control\org_teams.tsv" every five seconds.
-- do tiến trình Go ghi định kỳ mỗi 5 giây — đây là TRẠNG THÁI NỘI BỘ của tiến
-- trình bot, không phải trạng thái server, nên không có gói tin nào để hỏi
-- thẳng; phải đi qua file như mọi trao đổi Go<->Lua khác trong bot-control.
--
-- TEAM_PAGE_SIZE chặn số dòng hiển thị MỖI TRANG. Hộp thoại của engine này
-- không cuộn được — quá nhiều lựa chọn một lúc thì các dòng cuối bị mất hẳn
-- chứ không phải cuộn xuống thấy. Khớp mốc đã kiểm chứng ở AroundPlayer() cùng
-- file (giới hạn 8 dòng nội dung), trừ hao thêm cho hai nút chuyển trang.
tbAdminCard.TEAM_PAGE_SIZE = 5;

function tbAdminCard:OnDialog_BotAITeam(nPage)
	if self:IsBotAIAdmin() ~= 1 then
		me.Msg("Bạn không có quyền điều khiển Bot AI.");
		return 0;
	end
	nPage = tonumber(nPage) or 1;
	if (nPage < 1) then
		nPage = 1;
	end

	local tbFile = KLib.LoadTabFile("\\bot-control\\org_teams.tsv");
	if (not tbFile or #tbFile < 2) then
		Dialog:Say("Hiện không có PT bot nào đang online.",
			{"Quay lại", self.OnDialog_BotAI, self}, {"Kết thúc đối thoại"});
		return 0;
	end

	local tbAll = {};
	for nRow = 2, #tbFile do
		local szTarget = tbFile[nRow][1];
		local szDesc   = tbFile[nRow][2];
		if (szTarget and szTarget ~= "" and szDesc and szDesc ~= "") then
			table.insert(tbAll, {szTarget, szDesc});
		end
	end

	local nPageSize  = self.TEAM_PAGE_SIZE;
	local nPageCount = math.ceil(#tbAll / nPageSize);
	if (nPageCount < 1) then
		nPageCount = 1;
	end
	if (nPage > nPageCount) then
		nPage = nPageCount;
	end

	local tbOpt  = {};
	local nStart = (nPage - 1) * nPageSize + 1;
	local nEnd   = math.min(nStart + nPageSize - 1, #tbAll);
	for i = nStart, nEnd do
		local szTarget, szDesc = tbAll[i][1], tbAll[i][2];
		table.insert(tbOpt, {szDesc, self.ConfirmDismissTeam, self, szTarget, szDesc, nPage});
	end

	if (nPage > 1) then
		table.insert(tbOpt, {"<< Trang trước", self.OnDialog_BotAITeam, self, nPage - 1});
	end
	if (nPage < nPageCount) then
		table.insert(tbOpt, {"Trang sau >>", self.OnDialog_BotAITeam, self, nPage + 1});
	end
	table.insert(tbOpt, {"Quay lại", self.OnDialog_BotAI, self});
	table.insert(tbOpt, {"Kết thúc đối thoại"});

	local szMsg = string.format("PT bot đang online (trang %d/%d, tổng %d):", nPage, nPageCount, #tbAll);
	Dialog:Say(szMsg, tbOpt);
end

-- OnDialog_BotAIKinList liệt kê MỌI tộc/bang đã cấu hình, không riêng PT nghi
-- thức còn đang dựng dở như OnDialog_BotAITeam — đọc từ
-- "\bot-control\org_kins.tsv". Đây là danh sách để XEM tiến độ (gồm cả hảo hữu,
-- chỉ chạy SAU khi tộc đã lập xong, tức đúng lúc OnDialog_BotAITeam đã ngừng
-- nhắc tới tộc đó), không có thao tác nào đi kèm nên chọn dòng nào cũng không
-- làm gì — chỉ để đọc.
function tbAdminCard:OnDialog_BotAIKinList(nPage)
	if self:IsBotAIAdmin() ~= 1 then
		me.Msg("Bạn không có quyền điều khiển Bot AI.");
		return 0;
	end
	nPage = tonumber(nPage) or 1;
	if (nPage < 1) then
		nPage = 1;
	end

	local tbFile = KLib.LoadTabFile("\\bot-control\\org_kins.tsv");
	if (not tbFile or #tbFile < 2) then
		Dialog:Say("Chưa có tộc nào được cấu hình.",
			{"Quay lại", self.OnDialog_BotAI, self}, {"Kết thúc đối thoại"});
		return 0;
	end

	local tbAll = {};
	for nRow = 2, #tbFile do
		local szDesc = tbFile[nRow][1];
		if (szDesc and szDesc ~= "") then
			table.insert(tbAll, szDesc);
		end
	end

	local nPageSize  = self.TEAM_PAGE_SIZE;
	local nPageCount = math.ceil(#tbAll / nPageSize);
	if (nPageCount < 1) then
		nPageCount = 1;
	end
	if (nPage > nPageCount) then
		nPage = nPageCount;
	end

	local tbOpt  = {};
	local nStart = (nPage - 1) * nPageSize + 1;
	local nEnd   = math.min(nStart + nPageSize - 1, #tbAll);
	for i = nStart, nEnd do
		table.insert(tbOpt, {tbAll[i]});
	end

	if (nPage > 1) then
		table.insert(tbOpt, {"<< Trang trước", self.OnDialog_BotAIKinList, self, nPage - 1});
	end
	if (nPage < nPageCount) then
		table.insert(tbOpt, {"Trang sau >>", self.OnDialog_BotAIKinList, self, nPage + 1});
	end
	table.insert(tbOpt, {"Quay lại", self.OnDialog_BotAI, self});
	table.insert(tbOpt, {"Kết thúc đối thoại"});

	local szMsg = string.format("Danh sách Tộc/Bang (trang %d/%d, tổng %d):", nPage, nPageCount, #tbAll);
	Dialog:Say(szMsg, tbOpt);
end

function tbAdminCard:ConfirmDismissTeam(szTarget, szDesc, nPage)
	local szMsg = "Giải tán toàn bộ team này? Bot chỉ tạo lại sau khi mọi thành viên đã rời PT và hết 10 phút chờ.\n"..(szDesc or "");
	local tbOpt = {
		{"<color=red>Giải tán ngay<color>", self.QueueDismissTeam, self, szTarget},
		{"Quay lại", self.OnDialog_BotAITeam, self, nPage},
		{"Kết thúc đối thoại"},
	};
	Dialog:Say(szMsg, tbOpt);
end

function tbAdminCard:QueueDismissTeam(szTarget)
	return self:QueueBotAICommand("TEAM_DISMISS", szTarget, "giải tán team");
end

function tbAdminCard:AskBotAIAccount()
	Dialog:AskString("Tên nick tài khoản Bot", 16, self.QueueBotAILogin, self);
end

function tbAdminCard:AskBotAIRole()
	Dialog:AskString("Tên nhân vật Bot", 31, self.QueueBotAIRole, self);
end

function tbAdminCard:QueueBotAILogin(szUsername)
	return self:QueueBotAICommand("LOGIN_ACCOUNT", szUsername, "đăng nhập theo tài khoản");
end

function tbAdminCard:QueueBotAIRole(szRoleName)
	return self:QueueBotAICommand("LOGIN_ROLE", szRoleName, "đăng nhập theo nhân vật");
end

tbAdminCard.BOT_AI_BATCH_SIZES = {[10] = 1, [20] = 1, [100] = 1, [200] = 1};

function tbAdminCard:QueueBotAIBatch(nCount)
	nCount = tonumber(nCount) or 0;
	if self.BOT_AI_BATCH_SIZES[nCount] ~= 1 then
		me.Msg("Chỉ hỗ trợ gọi 10, 20, 100 hoặc 200 Bot.");
		return 0;
	end
	return self:QueueBotAICommand("LOGIN_BATCH", tostring(nCount), "gọi "..nCount.." Bot");
end

function tbAdminCard:QueueBotAIAll()
	return self:QueueBotAICommand("LOGIN_BATCH", "ALL", "gọi toàn bộ Bot");
end

function tbAdminCard:QueueBotAICommand(szAction, szTarget, szDescription)
	if self:IsBotAIAdmin() ~= 1 then
		me.Msg("Bạn không có quyền điều khiển Bot AI.");
		return 0;
	end
	
	szAction = tostring(szAction or "");
	szTarget = tostring(szTarget or "");
	szTarget = string.gsub(szTarget, "^%s*(.-)%s*$", "%1");
	if szTarget == "" or string.len(szTarget) > 31 then
		me.Msg("Tên nick Bot phải có từ 1 đến 31 byte.");
		return 0;
	end
	if string.find(szTarget, "[\t\r\n]") then
		me.Msg("Tên nick Bot chứa ký tự không hợp lệ.");
		return 0;
	end

	local nServerId = tonumber(GetServerId()) or 0;
	local nIssuedAt = tonumber(GetTime()) or 0;
	if nServerId < 1 or nIssuedAt < 1 then
		me.Msg("Không lấy được thông tin GameServer.");
		return 0;
	end

	self.nBotAICommandSequence = (self.nBotAICommandSequence or 0) + 1;
	local szRequestId = string.format("%d-%d-%d-%d", nIssuedAt, nServerId, me.nId or 0, self.nBotAICommandSequence);
	local szAdminAccount = string.gsub(tostring(me.szAccount or "unknown"), "[\t\r\n]", " ");
	local szAdminRole = string.gsub(tostring(me.szName or "unknown"), "[\t\r\n]", " ");
	local szQueueFile = string.format("\\bot-control\\commands_gs_%d.tsv", nServerId);
	local szCommand = string.format("v1\t%s\t%s\t%s\t%s\t%s\t%d\t%d\n",
		szRequestId, szAction, szTarget, szAdminAccount, szAdminRole, nServerId, nIssuedAt);

	if not KFile.ReadTxtFile(szQueueFile) then
		if KFile.WriteFile(szQueueFile, "") ~= 1 then
			me.Msg("Không tạo được hàng đợi Bot AI.");
			return 0;
		end
	end
	if KFile.AppendFile(szQueueFile, szCommand) ~= 1 then
		me.Msg("Không gửi được yêu cầu đăng nhập Bot AI.");
		return 0;
	end

	me.Msg("Đã gửi yêu cầu "..(szDescription or "Bot AI")..".");
	return 1;
end

function tbAdminCard:KhaiMoTongKim()
	GCExcute{"Battle:ScheduleSongJin"};
end
function tbAdminCard:CacSuKien()
local szMsg = "Vị trí hiện tại của bạn là "
local tbOpt = {
	  {"Tống Kim - AI", self.TestAi, self},
      {"Ta chỉ xem qua thôi..."},
		};
		Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:TestAi()
	GCExcute{"GoiNPCAI:AddNPCAi_GS"};
end
--------------------------------------------------------------------------------------------------------
function tbAdminCard:OnDialog_Lua()
local szMsg = "Chào mừng <color=cyan>"..me.szName.."<color> đến với <color=wheat>Kiếm Thế<color>. Xin mời lựa chọn:"
local tbOpt = {
    {"Xóa Task", self.XoaTaskCanThiet, self};
    {"Thêm Danh Hiệu", self.ThemDanhHieu, self};
	{"Thêm NPC", self.ThemNPC1, self};
	{"Xóa NPC", self.XoaNPC1, self};
	{"Thêm Vật Phẩm", self.ThemItem, self};
	{"Thêm Trang Bị", self.ThemTrangBi, self};
	{"Thử Kỹ Năng", self.TestThuSkill, self};
	{"Thêm Kỹ Năng", self.ThemKyNang, self};
	{"Xóa Kỹ Năng", self.XoaKyNang, self};
	{"Thử Nghiệm Pic", self.TestPic, self};
    {"Tăng Tốc Độ Đánh", self.TangTocDoDanh, self};
	{"<color=yellow>Hack Tăng Tốc (Chạy-Đánh)<color>",self.lsTangToc,self};
	{"Ta chỉ xem qua thôi..."},

		};
		Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:lsTangToc()
	local szMsg = "<pic=28>Game Master Cards \n Chào Admin <color=red>"..me.szName.. "<color> <pic=98> \n Kiếm Thế Chí Tôn";
	local tbOpt = {
		{"Tăng Tốc Chạy",self.TangTocChay,self};
		{"Hủy Tăng Tốc Chạy",self.HuyTangTocChay,self};
		{"Tăng Tốc Đánh",self.TangTocDanh,self};
		{"Hủy Tăng Tốc Đánh",self.HuyTangTocDanh,self};
		{"<color=pink>Trở Lại Trước<color>",self.NangCao,self};
		{"Ta Chỉ Xem Qua Thôi..."},
	};
	Dialog:Say(szMsg, tbOpt);
end

function tbAdminCard:TangTocChay()
	me.AddFightSkill(163,20);	-- 60级梯云纵
	me.AddFightSkill(91,20);
	me.AddFightSkill(132,20);
	me.AddFightSkill(177,20);
	me.AddFightSkill(209,20);
end

function tbAdminCard:HuyTangTocChay()
	me.DelFightSkill(163);	-- 60级梯云纵
	me.DelFightSkill(91);
	me.DelFightSkill(132);
	me.DelFightSkill(177);
	me.DelFightSkill(209);
end

function tbAdminCard:TangTocDanh()
	me.AddFightSkill(68,40); --Đường môn - Tâm ma
	me.AddFightSkill(75,40); --Đường môn - Tâm phách
	--me.AddFightSkill(150,40); --Thiên nhẫn - Thiên ma giải thể
	--me.AddFightSkill(158,40); --Thiên nhẫn - Xí không ma diệm
	me.AddFightSkill(183,40); --Côn lôn - Thiên thanh địa trọc
	me.AddFightSkill(193,40); --Côn lôn - Ngũ lôi chánh pháp
	me.AddFightSkill(204,40); --Minh giáo - Trấn ngục phá thiên kình
	me.AddFightSkill(212,40); --Minh giáo - Ly hỏa đại pháp
	--me.AddFightSkill(28,20); --Thiếu lâm - Hỗn nguyên nhất khí
	--me.AddFightSkill(37,20); --Thiếu lâm - Đạt ma vũ kinh
	--me.AddFightSkill(85,20); --Ngũ độc - Ngũ độc kỳ kinh
	--me.AddFightSkill(95,20); --Ngũ độc - Bách cổ độc kinh
	--me.AddFightSkill(105,20); --Nga my - Phật pháp vô biên
	--me.AddFightSkill(119,20); --Thúy yên - Băng cốt tuyết tâm
	--me.AddFightSkill(127,20); --Thúy yên - Băng cơ ngọc cốt
	--me.AddFightSkill(136,20); --Cái bang - Tiềm long tại uyên
	--me.AddFightSkill(142,20); --Cái bang - Bôn lưu đáo hải
	--me.AddFightSkill(166,20); --Võ đang - Thái cực vô ý
	--me.AddFightSkill(174,20); --Võ đang - Kiếm khí tung hoành
	--me.AddFightSkill(233,20); --Đoàn thị - Thiên long thần công
	--me.AddFightSkill(837,20); --Nga my - Kiểm ảnh phật quang
end

function tbAdminCard:HuyTangTocDanh()
	me.DelFightSkill(68);
	me.DelFightSkill(75);
	--me.DelFightSkill(150);
	--me.DelFightSkill(158);
	me.DelFightSkill(183);
	me.DelFightSkill(193);
	me.DelFightSkill(204);
	me.DelFightSkill(212);
	--me.DelFightSkill(28);
	--me.DelFightSkill(37);
	--me.DelFightSkill(85);
	--me.DelFightSkill(95);
	--me.DelFightSkill(105);
	--me.DelFightSkill(119);
	--me.DelFightSkill(127);
	--me.DelFightSkill(136);
	--me.DelFightSkill(142);
	--me.DelFightSkill(166);
	--me.DelFightSkill(174);
	--me.DelFightSkill(233);
	--me.DelFightSkill(837);
end

---------------------
function tbAdminCard:XoaNPC1()
	Dialog:AskNumber("ID Map",500,self.So2111,self, nSo15);
end
function tbAdminCard:So2111(nSo15)
Dialog:AskString("Nhập Tên",300000,self.KetQua123456 ,self, nSo15, tenboss);
end
function tbAdminCard:KetQua123456(nSo15,tenboss)
local nMapId, nPosX, nPosY = me.GetWorldPos();
ClearMapNpcWithName(nSo15, ""..tenboss.."");
me.Msg("<color=yellow>Đã xóa <color=Turquoise>"..tenboss.."<color> tại <color=Turquoise>"..GetMapNameFormId(nMapId).."<color> (Số "..nSo15..")<color>") 
end
function tbAdminCard:TestPic()
Dialog:AskNumber("Nhập Số", 999, self.TestAnhNC, self);
end
function tbAdminCard:TestAnhNC(szIDPic)
Dialog:Say("\n       <pic="..szIDPic..">")
end
--------------
function tbAdminCard:XoaTaskCanThiet()
Dialog:AskNumber("Nhập ID Task",9999,self.TaskCanXoa_1,self, nTaskXoa);
end
function tbAdminCard:TaskCanXoa_1(nTaskXoa)
local nCount = me.GetTask(nTaskXoa, 1);
local Msg = "Hiện tại task <color=green>"..nTaskXoa.."<color> đang là <color=cyan>"..nCount.."<color>"
local tbOpt = {
    {"Xóa Hết", self.TaskCanXoa_2, self,nTaskXoa};
	};
	Dialog:Say(Msg,tbOpt);
end
function tbAdminCard:TaskCanXoa_2(nTaskXoa)
local nCount = me.GetTask(nTaskXoa, 1);
me.SetTask(nTaskXoa, 1, 0*nCount);
end

function tbAdminCard:ThemDanhHieu()
Dialog:AskNumber("Nhập Genre",999,self.DanhHieu_1,self, nGenreDH);
end
function tbAdminCard:DanhHieu_1(nGenreDH)
Dialog:AskNumber("Nhập DetailType",999,self.DanhHieu_2 ,self, nGenreDH, nDetaiDH);
end
function tbAdminCard:DanhHieu_2(nGenreDH, nDetaiDH)
Dialog:AskNumber("Nhập Id",999,self.DanhHieu_3 ,self, nGenreDH, nDetaiDH,nIdDH);
end
function tbAdminCard:DanhHieu_3(nGenreDH, nDetaiDH,nIdDH)
Dialog:AskNumber("Nhập Rank",999,self.DanhHieu_4 ,self, nGenreDH, nDetaiDH,nIdDH,nRankDH);
end
function tbAdminCard:DanhHieu_4(nGenreDH, nDetaiDH,nIdDH,nRankDH)
me.AddTitle(nGenreDH, nDetaiDH,nIdDH,nRankDH);
end
function tbAdminCard:ThemTrangBi()
Dialog:AskNumber("Nhập Genre",300000,self.So11,self, nSo1);
end
function tbAdminCard:So11(nSo11)
Dialog:AskNumber("Nhập DetailType",300000,self.So22 ,self, nSo11, nSo22);
end
function tbAdminCard:So22(nSo11,nSo22)
Dialog:AskNumber("Nhập ParticularType",300000,self.So33 ,self, nSo11, nSo22,nSo33);
end
function tbAdminCard:So33(nSo11,nSo22,nSo33)
Dialog:AskNumber("Nhập Level",10,self.So44 ,self, nSo11, nSo22,nSo33,nSo44);
end
function tbAdminCard:So44(nSo11,nSo22,nSo33,nSo44)
Dialog:AskNumber("Nhập Series",16,self.So55 ,self, nSo11, nSo22,nSo33,nSo44,nSo55);
end
function tbAdminCard:So55(nSo11,nSo22,nSo33,nSo44,nSo55)
Dialog:AskNumber("Cấp Cường Hóa",16,self.KetQua11 ,self, nSo11, nSo22,nSo33,nSo44,nSo55,nSo66);
end
function tbAdminCard:KetQua11(nSo11, nSo22,nSo33,nSo44,nSo55,nSo66)
local pItem = me.AddItem(nSo11, nSo22,nSo33,nSo44,nSo5,nSo66);
		
		me.Msg("Add thành công "..pItem.szName.." cường hóa cấp "..nSo66.."");
end
function tbAdminCard:ThemNPC1()
	Dialog:AskNumber("Nhập ID NPC",300000,self.SoIDNPC,self, nSoIDNPC);
end
function tbAdminCard:SoIDNPC(nSoIDNPC)
Dialog:AskNumber("Nhập Level NPC",255,self.KetQuaGoiNPC ,self, nSoIDNPC, nSoLevelNPC);
end
function tbAdminCard:KetQuaGoiNPC(nSoIDNPC, nSoLevelNPC)
local nMapId, nPosX, nPosY = me.GetWorldPos();
local pNpc = KNpc.Add2(nSoIDNPC, nSoLevelNPC, 0, nMapId, nPosX, nPosY)
-- KNpc.Add2(szIDNPC, 255, 0, nMapId, nPosX, nPosY)
me.Msg("<color=yellow>Đã gọi <color=Turquoise>"..pNpc.szName.."<color> (Cấp "..nSoLevelNPC..") tại <color=Turquoise>"..GetMapNameFormId(nMapId).."<color> tọa độ <color=Turquoise>"..math.floor(nPosX/8).."/"..math.floor(nPosY/16).."<color>")
end
function tbAdminCard:ThemItem()
Dialog:AskNumber("Nhập Genre",300000,self.So1,self, nSo1);
-- me.AddTitle(13,1,1,9)
end
function tbAdminCard:So1(nSo1)
Dialog:AskNumber("Nhập DetailType",300000,self.So2 ,self, nSo1, nSo2);
end
function tbAdminCard:So2(nSo1,nSo2)
Dialog:AskNumber("Nhập ParticularType",300000,self.So3 ,self, nSo1, nSo2,nSo3);
end
function tbAdminCard:So3(nSo1,nSo2,nSo3)
Dialog:AskNumber("Nhập Level",300000,self.So4 ,self, nSo1, nSo2,nSo3,nSo4);
end
function tbAdminCard:So4(nSo1,nSo2,nSo3,nSo4)
Dialog:AskNumber("Nhập Số Lượng",5000,self.KetQua ,self, nSo1, nSo2,nSo3,nSo4,nSo5);
end
function tbAdminCard:KetQua(nSo1, nSo2,nSo3,nSo4,nSo5)
me.AddStackItem(nSo1, nSo2,nSo3,nSo4,nil,nSo5);
end
--------------
function tbAdminCard:XoaKyNang()
-- Dialog:AskNumber("ID Skill", 9999, self.XoaKyNang1, self);
me.DelFightSkill(332);
end
function tbAdminCard:XoaKyNang1(nIDSkill12)
		me.DelFightSkill(nIDSkill12);
end
function tbAdminCard:ThemKyNang()
Dialog:AskNumber("ID Skill", 9999, self.ThemKyNang1, self);
end
function tbAdminCard:ThemKyNang1(nIDSkill1)
Dialog:AskNumber("Nhập Level",300000,self.KetQuaSkill ,self, nIDSkill1, nIDSkill2);
end
function tbAdminCard:KetQuaSkill(nIDSkill1, nIDSkill2)
		me.AddFightSkill(nIDSkill1,nIDSkill2);
end
-------------

function tbAdminCard:TestThuSkill()
Dialog:AskNumber("ID Skill", 9999, self.TestSkill12, self);
end
function tbAdminCard:TestSkill12(szIDSkill)
me.CastSkill(szIDSkill, 1, -1, me.GetNpc().nIndex);
end

function tbAdminCard:TangTocDoDanh()
local szMsg = "Vị trí hiện tại của bạn là "
local tbOpt = {
	{"Ngoại Công", self.SpeedNgoaiCong, self},
	{"Nội Công", self.SpeedNoiCong, self},
		};
		Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:SpeedNgoaiCong()
Dialog:AskNumber("Nhập Số", 54, self.SpeedNgoaiCong1, self);
end
function tbAdminCard:SpeedNgoaiCong1(szSpeedNgoaiCong)
me.AddFightSkill(37,szSpeedNgoaiCong) -- Đạt Ma Vũ Kinh (Thiếu Lâm Bổng)
me.AddFightSkill(28,szSpeedNgoaiCong) -- Hỗn Nguyên Nhất Khí (Thiếu Lâm Đao)
me.AddFightSkill(204,szSpeedNgoaiCong) -- Trấn Ngục Phá Thiên (Minh Giáo Chùy)
me.AddFightSkill(85,szSpeedNgoaiCong) -- Ngũ Độc Kỳ Kinh (Ngũ Độc Đao)
me.AddFightSkill(68,szSpeedNgoaiCong) -- Tâm Ma (Đường Môn Tụ Tiễn)
me.AddFightSkill(75,szSpeedNgoaiCong) -- Tâm Phách (Đường Môn Bẫy)
me.AddFightSkill(127,szSpeedNgoaiCong) -- Băng Cơ Ngọc Cốt (Thúy Yên Đao)
me.AddFightSkill(142,szSpeedNgoaiCong) -- Bôn Lưu Đáo Hải (Cái Bang Bổng)
me.AddFightSkill(105,szSpeedNgoaiCong) -- Phật Pháp Vô Biên (Thiên Nhẫn Thương)
me.AddFightSkill(174,szSpeedNgoaiCong) -- Kiếm Khí Tung Hoành (Võ Đang Kiếm)
me.AddFightSkill(183,szSpeedNgoaiCong) -- Thiên Thanh Địa Trọc (Côn Lôn Đao)
end
function tbAdminCard:SpeedNoiCong()
Dialog:AskNumber("Nhập Số", 54, self.SpeedNgoaiCong1, self);
end
function tbAdminCard:SpeedNoiCong1(szSpeedNoiCong)
me.AddFightSkill(212,szSpeedNgoaiCong) -- Ly Hỏa Đại Pháp (Minh Giáo Kiếm)
me.AddFightSkill(95,szSpeedNgoaiCong) -- Bách Cổ Độc Kinh (Ngũ Độc Chưởng)
me.AddFightSkill(233,szSpeedNgoaiCong) -- Thiên Long Thần Công (Đoàn Thị Kiếm)
me.AddFightSkill(105,szSpeedNgoaiCong) -- Phật Pháp Vô Biên (Nga Mi Chưởng)
me.AddFightSkill(119,szSpeedNgoaiCong) -- Băng Cốt Tuyết Tâm (Thúy Yên Kiếm)
me.AddFightSkill(136,szSpeedNgoaiCong) -- Tiềm Long Tại Uyên (Cái Bang CHưởng)
me.AddFightSkill(158,szSpeedNgoaiCong) -- Xí Không Ma Diệm (Thiên Nhẫn Đao)
me.AddFightSkill(166,szSpeedNgoaiCong) -- Thái Cực Vô Ý (Võ Đang Khí)
me.AddFightSkill(193,szSpeedNgoaiCong) -- Ngũ Lôi Chánh Pháp (Côn Lôn Kiếm)
end
--------------------------------------------------------------------------------------------------------


function tbAdminCard:OnDialog_gotaytuy()
	me.NewWorld(255, 6560, 6624);
end
function tbAdminCard:Tuluyen()
	me.AddXiuWeiTime(10000000);
end
function tbAdminCard:OnDialog_GM()
	local nIsHide	= GM.tbGMRole:IsHide();
	
	local tbOpt = {
		
		{(nIsHide == 1 and "Hủy ẩn thân") or "Bắt đầu ẩn thân", "GM.tbGMRole:SetHide", 1 - nIsHide},
		{"Nhập tên nhân vật", self.AskRoleName, self},
		{"Người chơi bên cạnh", self.AroundPlayer, self},
		{"Thao tác gần đây", self.RecentPlayer, self},
		{"Tự điều chỉnh cấp", self.AdjustLevel, self},
		{"Reload Script", self.Reload, self},
	
		{"<color=yellow>Phóng viên thi đấu liên server<color>", self.LookWldh, self},
		{"<color=yellow>Hoàng Lăng không giới hạn<color>", self.SuperQinling, self},
		{"Ta chưa cần"},
	};
	
	Dialog:Say("\n  Các bạn vất vả rồi!<pic=28>\n\n     Vì nhân dân phục vụ<pic=98><pic=98><pic=98>", tbOpt);
	
	return 0;
end;
function tbAdminCard:SuperQinling()
	me.NewWorld(1536, 1567, 3629);
	me.SetTask(2098, 1, 0);
	me.AddSkillState(1413, 4, 1, 2 * 60 * 60 * Env.GAME_FPS, 1, 1);
end

function tbAdminCard:Reload()
	local nRet1	= DoScript("\\script\\item\\class\\gmcard.lua");
	local nRet2	= DoScript("\\script\\misc\\gm_role.lua");
	local szMsg	= "Reloaded!!("..nRet1..","..nRet2..GetLocalDate(") %Y-%m-%d %H:%M:%S");
	me.Msg(szMsg);
	print(szMsg);
end

function tbAdminCard:AskRoleName()
	Dialog:AskString("Tên nhân vật", 16, self.OnInputRoleName, self);
end

function tbAdminCard:OnInputRoleName(szRoleName)
	local nPlayerId	= KGCPlayer.GetPlayerIdByName(szRoleName);
	if (not nPlayerId) then
		Dialog:Say("Tên này không tồn tại!", {"Nhập lại", self.AskRoleName, self}, {"Kết thúc đối thoại"});
		return;
	end
	
	self:ViewPlayer(nPlayerId);
end

function tbAdminCard:ViewPlayer(nPlayerId)
	-- 插入最近玩家列表
	local tbRecentPlayerList	= self.tbRecentPlayerList or {};
	self.tbRecentPlayerList		= tbRecentPlayerList;
	for nIndex, nRecentPlayerId in ipairs(tbRecentPlayerList) do
		if (nRecentPlayerId == nPlayerId) then
			table.remove(tbRecentPlayerList, nIndex);
			break;
		end
	end
	if (#tbRecentPlayerList >= self.MAX_RECENTPLAYER) then
		table.remove(tbRecentPlayerList);
	end
	table.insert(tbRecentPlayerList, 1, nPlayerId);

	local szName	= KGCPlayer.GetPlayerName(nPlayerId);
	local tbInfo	= GetPlayerInfoForLadderGC(szName);
	local tbState	= {
		[0]		= "Không online",
		[-1]	= "Đang xử lý",
		[-2]	= "Auto?",
	};
	local nState	= KGCPlayer.OptGetTask(nPlayerId, KGCPlayer.TSK_ONLINESERVER);
	local tbText	= {
		{"Tên", szName},
		{"Tài khoản", tbInfo.szAccount},
		{"Cấp", tbInfo.nLevel},
		{"Giới tính", (tbInfo.nSex == 1 and "Nữ") or "Nam"},
		{"Hệ phái", Player:GetFactionRouteName(tbInfo.nFaction, tbInfo.nRoute)},
		{"Tộc", tbInfo.szKinName},
		{"Bang hội", tbInfo.szTongName},
		{"Uy danh", KGCPlayer.GetPlayerPrestige(nPlayerId)},
		{"Trạng thái", (tbState[nState] or "<color=green>Trên mạng<color>") .. "("..nState..")"},
	}
	local szMsg	= "";
	for _, tb in ipairs(tbText) do
		szMsg	= szMsg .. "\n  " .. Lib:StrFillL(tb[1], 6) .. tostring(tb[2]);
	end
	local szButtonColor	= (nState > 0 and "") or "<color=gray>";
	local tbOpt = {
		{szButtonColor.."Kéo hắn qua đây", "GM.tbGMRole:CallHimHere", nPlayerId},
		{szButtonColor.."Đưa ta đi", "GM.tbGMRole:SendMeThere", nPlayerId},
		{szButtonColor.."Cho hắn rớt mạng", "GM.tbGMRole:KickHim", nPlayerId},
		{"Đưa vào thiên lao", "GM.tbGMRole:ArrestHim", nPlayerId},
		{"Thoát khỏi thiên lao", "GM.tbGMRole:FreeHim", nPlayerId},
		{"Gửi thư", self.SendMail, self, nPlayerId},
		{"Kết thúc đối thoại"},
	};
	Dialog:Say(szMsg, tbOpt);
end

function tbAdminCard:RecentPlayer()
	local tbOpt	= {};
	for nIndex, nPlayerId in ipairs(self.tbRecentPlayerList or {}) do
		local szName	= KGCPlayer.GetPlayerName(nPlayerId);
		local nState	= KGCPlayer.OptGetTask(nPlayerId, KGCPlayer.TSK_ONLINESERVER);
		tbOpt[#tbOpt+1]	= {((nState > 0 and "<color=green>") or "")..szName, self.ViewPlayer, self, nPlayerId};
	end
	tbOpt[#tbOpt + 1]	= {"Kết thúc đối thoại"};
	
	Dialog:Say("Người chơi cần chọn: ", tbOpt);
end

function tbAdminCard:AroundPlayer()
	local tbPlayer	= {};
	local _, nMyMapX, nMyMapY	= me.GetWorldPos();
	for _, pPlayer in ipairs(KPlayer.GetAroundPlayerList(me.nId, 50)) do
		if (pPlayer.szName ~= me.szName) then
			local _, nMapX, nMapY	= pPlayer.GetWorldPos();
			local nDistance	= (nMapX - nMyMapX) ^ 2 + (nMapY - nMyMapY) ^ 2;
			tbPlayer[#tbPlayer+1]	= {nDistance, pPlayer};
		end
	end
	local function fnLess(tb1, tb2)
		return tb1[1] < tb2[1];
	end
	table.sort(tbPlayer, fnLess);
	local tbOpt	= {};
	for _, tb in ipairs(tbPlayer) do
		local pPlayer	= tb[2];
		tbOpt[#tbOpt+1]	= {pPlayer.szName, self.ViewPlayer, self, pPlayer.nId};
		if (#tbOpt >= 8) then
			break;
		end
	end
	tbOpt[#tbOpt + 1]	= {"Kết thúc đối thoại"};
	
	Dialog:Say("Người chơi cần chọn: ", tbOpt);
end

function tbAdminCard:AdjustLevel()
	local nMaxLevel	= GM.tbGMRole:GetMaxAdjustLevel();
	Dialog:AskNumber("Đẳng cấp kỳ vọng (1-"..nMaxLevel..")", nMaxLevel, "GM.tbGMRole:AdjustLevel");
end

function tbAdminCard:SendMail(nPlayerId)
	Dialog:AskString("Nội dung thư", 500, "GM.tbGMRole:SendMail", nPlayerId);
end

function tbAdminCard:LookWldh()
	if not GLOBAL_AGENT then
		local szMsg = "Lối vào cho phóng viên thi đấu liên server <pic=98><pic=98><pic=98>";
		local tbOpt = {
			{"Vào Đảo Anh Hùng", self.EnterGlobalServer, self},
			{"Xin đợi"}};
		Dialog:Say(szMsg, tbOpt);
		return 0;
	end
	local szMsg = "Lối vào cho phóng viên thi đấu liên server <pic=98><pic=98><pic=98>";
	local tbOpt = {
			{"返回英雄岛", self.ReturnGlobalServer, self},
			{"返回临安府", self.ReturnMyServer, self},
			{"Xem trận chung kết Đơn đấu", self.Wldh_SelectFaction, self},
			{"Xem trận chung kết Song đấu", self.Wldh_SelectVsState, self, 2, 1},
			{"Xem trận chung kết Tam đấu", self.Wldh_SelectVsState, self, 3, 1},
			{"Xem trận chung kết Ngũ đấu", self.Wldh_SelectVsState, self, 4, 1},
			{"Xem trận chung kết Đoàn thể đấu", self.Wldh_SelectBattleVsState, self},
			{"Xin đợi"},
		};
	Dialog:Say(szMsg, tbOpt);
end

function tbAdminCard:ReturnMyServer()
	me.GlobalTransfer(29, 1694, 4037);
end

function tbAdminCard:Wldh_SelectBattleVsState()
	local szMsg = "";
	local tbOpt = {
		{"Đấu trường đoàn thể hạng 1 (Kim)", self.Wldh_EnterBattleMap, self, 1, 1},
		{"Đấu trường đoàn thể hạng 1 (Tống)", self.Wldh_EnterBattleMap, self, 1, 2},
		{"Đấu trường đoàn thể tứ kết (Kim 1)", self.Wldh_EnterBattleMap, self, 1, 1},
		{"Đấu trường đoàn thể tứ kết (Tống 1)", self.Wldh_EnterBattleMap, self, 1, 2},
		{"Đấu trường đoàn thể tứ kết (Kim 2)", self.Wldh_EnterBattleMap, self, 2, 1},
		{"Đấu trường đoàn thể tứ kết (Tống 2)", self.Wldh_EnterBattleMap, self, 2, 2},
		{"Quay lại", self.LookWldh, self},
		{"Kết thúc đối thoại"},		
	};
	Dialog:Say(szMsg, tbOpt);
end

function tbAdminCard:Wldh_EnterBattleMap(nAreaId, nCamp)
	local tbMap = {
		[1] = 1631,
		[2] = 1632,
	};
	local tbPos = {
		[1] = {1767, 2977},
		[2] = {1547, 3512},
	};	
	local nMapId = tbMap[nAreaId];
	
	me.NewWorld(nMapId, unpack(tbPos[nCamp]));
end

function tbAdminCard:Wldh_SelectFaction()
	local szMsg = "Chọn môn phái muốn xem?";
	local tbOpt = {};
	for i=1, 12  do
		table.insert(tbOpt, {Player:GetFactionRouteName(i).."Chung kết", self.Wldh_SelectVsState, self, 1, i});
	end

	table.insert(tbOpt, {"Quay lại", self.LookWldh, self});
	table.insert(tbOpt, {"Để ta suy nghĩ"});
	Dialog:Say(szMsg, tbOpt);	
end

function tbAdminCard:Wldh_SelectVsState(nType, nReadyId)
	local szMsg = "Chọn hạng mục muốn xem?";
	local tbOpt = {
		{"Đấu trường hạng 1", self.Wldh_SelectPkMap, self, nType, nReadyId, 1},
		{"Đấu trường tứ kết", self.Wldh_SelectPkMap, self, nType, nReadyId, 2},
		{"Đấu trường top 8", self.Wldh_SelectPkMap, self, nType, nReadyId, 4},
		{"Đấu trường top 16", self.Wldh_SelectPkMap, self, nType, nReadyId, 8},
		{"Đấu trường top 32", self.Wldh_SelectPkMap, self, nType, nReadyId, 16},
		{"Quay lại", self.LookWldh, self},
		{"Kết thúc đối thoại"},
		};
	Dialog:Say(szMsg, tbOpt);
end

function tbAdminCard:Wldh_SelectPkMap(nType, nReadyId, nMapCount)
	local szMsg = "Chọn đấu trường muốn xem?";
	local tbOpt = {};
	for i=1, nMapCount do
		local szSelect = string.format("Đấu trường (%s)", i);
		table.insert(tbOpt, {szSelect, self.Wldh_EnterPkMap, self, nType, nReadyId, i});
	end
	table.insert(tbOpt, {"Quay lại", self.LookWldh, self});
	table.insert(tbOpt, {"Để ta suy nghĩ"});	
	Dialog:Say(szMsg, tbOpt);	
end

function tbAdminCard:Wldh_EnterPkMap(nType, nReadyId, nAearId)
	local nMapId = Wldh:GetMapMacthTable(nType)[nReadyId];
	local nPosX, nPosY = unpack(Wldh:GetMapPKPosTable(nType)[nAearId]);
	me.NewWorld(nMapId, nPosX, nPosY);
end

function tbAdminCard:EnterGlobalServer()
	local nGateWay = Transfer:GetTransferGateway();
	if nGateWay <= 0  then
		nGateWay = tonumber(string.sub(GetGatewayName(), 5, 8));
		me.SetTask(Transfer.tbServerTaskId[1], Transfer.tbServerTaskId[2], nGateWay);
	end
	local nMapId = Wldh.Battle.tbLeagueName[nGateWay] and Wldh.Battle.tbLeagueName[nGateWay][2];
	if not nMapId then
		Dialog:Say("你所在的区服不允许进入英雄岛。");
		return 0;
	end
	local nCanSure = Map:CheckGlobalPlayerCount(nMapId);
	if nCanSure < 0 then
		me.Msg("前方道路不通。");
		return 0;
	end
	if nCanSure == 0 then
		me.Msg("武林大会场地人数已满，请稍后再尝试。");
		return 0;
	end
	me.GlobalTransfer(nMapId, 1648, 3377);
end

function tbAdminCard:ReturnGlobalServer()
	local nGateWay = Transfer:GetTransferGateway();
	if not Wldh.Battle.tbLeagueName[nGateWay] then
		me.NewWorld(1609, 1680, 3269);
		return 0;
	end
	local nMapId = Wldh.Battle.tbLeagueName[nGateWay][2];
	if nMapId then
		me.NewWorld(nMapId, 1680, 3269);
		return 0;
	end
	me.NewWorld(1609, 1680, 3269);
end
function tbAdminCard:OnDialog_Admin()
	if me.nLevel < 120 then
	me.AddFightSkill(163,60);	-- 60级梯云纵
	me.AddFightSkill(91,60);
	me.AddFightSkill(1417,5);
	me.AddLevel(120-me.nLevel);
		me.AddItem(1,12,33,4);
		me.AddItem(21,9,1,1);
me.AddItem(21,9,2,1);
me.AddItem(21,9,3,1);
	end
	
	local szMsg = "Ta có thể giúp gì cho ngươi";
	local tbOpt = {

	{"Nhận hỗ trợ tân thủ",self.Point,self},
		{"Nhận vật phẩm hỗ trợ",self.GM,self},
		{"Nhận trang bị",self.TrangBi,self},
		{"Nhận Set Đồ Cuối Đã +16",self.DoCuoi12,self},
		{"Nhận Set Đồ Cuối Đã +16",self.DoCuoi13,self},
		{"Reset Skill",self.Resetskill,self},
			{"Danh Vọng" , self.OnDialog_AddRepute, self},
				{"Đồng Hành" , self.Donghanh, self},
				{"không có gì"},
	};
	Dialog:Say(szMsg, tbOpt);
	end
function tbAdminCard:Donghanh()
	local szMsg = "Hãy chọn lấy thứ ngươi muốn đi :";
	local tbOpt=
	{
		{"Nhận Thiệp lụa",self.Thieplua,self},
		{"Nhận Thiệp bạc",self.Thiepbac,self},
		{"Nhận Sách Kinh nghiệm đồng hành",self.Kinhnghiemdonghanh,self},
		{"Nhận Sách Kinh nghiệm đồng hành2",self.Kinhnghiemdonghanh2,self},
		{"Nhận Mật Tịch đồng hành",self.Mattichdonghanh,self},
		{"Nhận Tinh phách",self.Tinhphach,self},
		{"Đồng hành tẩy tủy kinh",self.Donghanhtaytuy,self},
		{"Tiền du long",self.Tiendulong,self},
		{"Nhận Đồng Hành",self.Nhandonghanh,self},
		{"Bồ đề quả",self.Bodequa,self},
				{"không có gì"},
	};

	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:Bodequa()
me.AddItem(18,1,564,1);
me.AddItem(18,1,564,1);
me.AddItem(18,1,564,1);
me.AddItem(18,1,564,1);
me.AddItem(18,1,564,1);
end
function tbAdminCard:Donghanhtaytuy()
me.AddItem(18,1,616,1);
me.AddItem(18,1,617,2);
end
function tbAdminCard:Nhandonghanh()
me.AddItem(18,1,666,1);
me.AddItem(18,1,666,2);
me.AddItem(18,1,666,3);
me.AddItem(18,1,666,4);
me.AddItem(18,1,666,5);
me.AddItem(18,1,666,6);
me.AddItem(18,1,666,7);
me.AddItem(18,1,666,8);
end

function tbAdminCard:Tiendulong()

for i=1,1000 do
		if me.CountFreeBagCell() > 0 then
			me.AddItem(18,1,553,1);
		else
			break
		end
	end
end
function tbAdminCard:Mattichdonghanh()
me.AddItem(18,1,554,1);
me.AddItem(18,1,554,2);
me.AddItem(18,1,554,3);

end
function tbAdminCard:Tinhphach()
me.AddItem(18,1,544,1);
me.AddItem(18,1,544,2);
me.AddItem(18,1,544,3);
me.AddItem(18,1,544,4);

end
function tbAdminCard:Kinhnghiemdonghanh()
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
me.AddItem(18,1,543,1);
end
function tbAdminCard:Kinhnghiemdonghanh2()
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
me.AddItem(18,1,543,2);
end
function tbAdminCard:Thieplua()
me.AddItem(18,1,541,1);
me.AddItem(18,1,541,1);
me.AddItem(18,1,541,1);
me.AddItem(18,1,541,1);
me.AddItem(18,1,541,1);
end
function tbAdminCard:Thiepbac()
me.AddItem(18,1,541,2);
me.AddItem(18,1,541,2);
me.AddItem(18,1,541,2);
me.AddItem(18,1,541,2);
me.AddItem(18,1,541,2);
end
function tbAdminCard:Point()
	local szMsg = "Hãy chọn lấy thứ ngươi muốn đi :";
	local tbOpt=
	{
		{"Lên level 5 lv",self.LenLevel150,self},
		{"Nhận Tiền Bạc Đồng",self.DongKhoa2,self},
		{"Nhận đồng khóa",self.DongKhoa,self},
		{"Nhận bạc khóa",self.BacKhoa,self},
		{"Nhận Bạc thường",self.Bacthuong,self},
		{"Nhận Đồng thường",self.Dongthuong,self},
		{"Skill 120 các phái",self.Skill,self},
		{"Point",self.Point1,self},
		{"Skill Point",self.SkilPoint1,self},
		{"Nhận Đồng thường"},
				{"không có gì"},
	};

	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:DongKhoa2()
--me.Earn(500000000,0);
--me.AddJbCoin(500000000);
me.AddBindCoin(5000);
me.AddBindMoney(5000);
end
function tbAdminCard:Bacthuong()
me.Earn(500000000,0);
end
function tbAdminCard:Resetskill()
me.ResetFightSkillPoint();
end
function tbAdminCard:Point1()
me.AddPotential(1000);
end
function tbAdminCard:SkilPoint1()
me.AddFightSkillPoint(100);
end
function tbAdminCard:Trancao()
me.AddItem(1,15,19,3);
me.AddItem(1,15,12,3);
me.AddItem(1,15,13,3);
me.AddItem(1,15,14,3);
me.AddItem(1,15,15,3);
me.AddItem(1,15,16,3);
me.AddItem(1,15,17,3);
me.AddItem(1,15,18,3);
end
function tbAdminCard:Skill()

local nFaction = me.nFaction;
	if (nFaction == 0) then
		Dialog:Say("Bạn hãy gia nhập phái");
		return;
	end
if (1 == nFaction) then
	me.AddFightSkill(820,60);
	me.AddFightSkill(822,60);
	elseif (2 == nFaction) then
	me.AddFightSkill(824,60);
	me.AddFightSkill(826,60);
	elseif (3 == nFaction) then
	me.AddFightSkill(828,60);
	me.AddFightSkill(830,60);
	elseif (4 == nFaction) then
	me.AddFightSkill(832,60);
	me.AddFightSkill(834,60);
	elseif (5 == nFaction) then
	me.AddFightSkill(836,60);
	me.AddFightSkill(838,60);
	elseif (6 == nFaction) then
	me.AddFightSkill(840,60);
	me.AddFightSkill(842,60);
	elseif (7 == nFaction) then
	me.AddFightSkill(844,60);
	me.AddFightSkill(846,60);
	elseif (8 == nFaction) then
	me.AddFightSkill(848,60);
	me.AddFightSkill(850,60);
	elseif (9 == nFaction) then
	me.AddFightSkill(852,60);
	me.AddFightSkill(854,60);
	elseif (10 == nFaction) then
		me.AddFightSkill(861,60);
	me.AddFightSkill(856,60);
	me.AddFightSkill(858,60);
	elseif (11 == nFaction) then
		me.AddFightSkill(861,60);
	me.AddFightSkill(860,60);
	me.AddFightSkill(862,60);
	elseif (12 == nFaction) then
	me.AddFightSkill(864,60);
	me.AddFightSkill(866,60);
	else
		Dbg:WriteLogEx(Dbg.LOG_INFO, "Hỗ Trợ tân thủ", me.szName, "Bạn chưa gia nhập phái", nFaction);
	end

end
function tbAdminCard:Dongthuong()
me.AddJbCoin(50);
end

function tbAdminCard:LenLevel150()
	me.AddLevel(5);
end

function tbAdminCard:DongKhoa()
	me.AddBindCoin(500000000);
end

function tbAdminCard:BacKhoa()
	me.AddBindMoney(500000000);
end

function tbAdminCard:GM()
	local szMsg = "Danh sách vật phẩm hỗ trợ:";
	local tbOpt = 
	{	
		{"Nhận Luyện hóa đồ",self.MatNa,self},
		{"Nhận Tinh lực",self.TinhLuc,self},
		{"Nhận Hoạt lực",self.HoatLuc,self},
		{"Nhận Huyền tinh",self.HuyenTinh,self},
		{"Nhận Ngũ hành hồn thạch",self.NguHanhHonThach,self},
		{"Nhận Danh vọng",self.Danhvong,self},
		{"Nhận Đồ nhiệm vụ 110",self.nhiemvu110,self},
		{"Nhận Cầu hồn ngọc",self.Cauhon,self},
		{"Nhận New item",self.New,self},
		{"không có gì"},
	};
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:OnDialog_Nhiemvu()
local szMsg= "Hãy Lựa chọn";
local tbOpt = {};
		table.insert(tbOpt, {"Danh Vọng Nghĩa Quân" , self.Nghiaquan, self});
		table.insert(tbOpt, {"Danh Vọng Quân Doanh" , self.Quandoanh, self});
		table.insert(tbOpt, {"Danh Vọng Học Tạo đồ" , self.Hoctaodo, self});
		table.insert(tbOpt, {"Ta chỉ ghé ngang qua"});
		Dialog:Say(szMsg, tbOpt);
end
function tbAdminCard:Nghiaquan()
		me.AddRepute(1,1,30000);
	end

	function tbAdminCard:Quandoanh()
		me.AddRepute(1,2,30000);
	end

	function tbAdminCard:Hoctaodo()
		me.AddRepute(1,3,30000);
	end

function tbAdminCard:OnDialog_Tongkim()
local szMsg= "Hãy Lựa chọn";
local tbOpt = {};
		table.insert(tbOpt, {"Danh Vọng Dương Châu" , self.Duongchau, self});
		table.insert(tbOpt, {"Danh Vọng Phượng Tường" , self.Phuongtuong, self});
		table.insert(tbOpt, {"Danh Vọng Tương Dương" , self.Tuongduong, self});
		table.insert(tbOpt, {"Ta chỉ ghé ngang qua"});
		Dialog:Say(szMsg, tbOpt);
end
function tbAdminCard:Duongchau()
		me.AddRepute(2,1,30000);
	end
function tbAdminCard:Phuongtuong()
		me.AddRepute(2,2,30000);
	end
function tbAdminCard:Tuongduong()
		me.AddRepute(2,3,30000);
	end

function tbAdminCard:OnDialog_Monphai()
local szMsg= "Hãy Lựa chọn";
local tbOpt = {};
		table.insert(tbOpt, {"Danh Vọng Thiếu Lâm" , self.Thieulam, self});
		table.insert(tbOpt, {"Danh Vọng Thiên Vương" , self.Thienvuong, self});
		table.insert(tbOpt, {"Danh Vọng Đường Môn" , self.Duongmon, self});	
		table.insert(tbOpt, {"Danh Vọng Ngũ Độc" , self.Ngudoc, self});
		table.insert(tbOpt, {"Danh Vọng Nga Mi" , self.Ngami, self});
		table.insert(tbOpt, {"Danh Vọng Thúy Yên" , self.Thuyyen, self});
		table.insert(tbOpt, {"Danh Vọng Cái Bang" , self.Caibang, self});
		table.insert(tbOpt, {"Danh Vọng Thiên Nhẫn" , self.Thiennhan, self});
		table.insert(tbOpt, {"Danh Vọng Võ Đang" , self.Vodang, self});
		table.insert(tbOpt, {"Danh Vọng Côn Lôn" , self.Conlon, self});
		table.insert(tbOpt, {"Danh Vọng Minh Giáo" , self.Minhgiao, self});
		table.insert(tbOpt, {"Danh Vọng Đại Lý Đoàn thị" , self.Doanthi, self});
		table.insert(tbOpt, {"Ta chỉ ghé ngang qua"});
		Dialog:Say(szMsg, tbOpt);
end
function tbAdminCard:Thieulam()
		me.AddRepute(3,1,30000);
	end

	function tbAdminCard:ThienVuong()
		me.AddRepute(3,2,30000);
	end

	function tbAdminCard:Duongmon()
		me.AddRepute(3,3,30000);
	end

	function tbAdminCard:Ngudoc()
		me.AddRepute(3,4,30000);
	end

	function tbAdminCard:Ngami()
		me.AddRepute(3,5,30000);
	end

	function tbAdminCard:Thuyyen()
		me.AddRepute(3,6,30000);
	end

	function tbAdminCard:Caibang()
		me.AddRepute(3,7,30000);
	end

	function tbAdminCard:Thiennhan()
		me.AddRepute(3,8,30000);
	end

	function tbAdminCard:Vodang()
		me.AddRepute(3,9,30000);
	end

	function tbAdminCard:Conlon()
		me.AddRepute(3,10,30000);
	end

	function tbAdminCard:Minhgiao()
		me.AddRepute(3,11,30000);
	end

	function tbAdminCard:Doanthi()
		me.AddRepute(3,12,30000);
	end

function tbAdminCard:Giatoc()
		me.AddRepute(4,1,30000);
	end

	function tbAdminCard:OnDialog_Hoatdong()
local szMsg= "Hãy Lựa chọn";
local tbOpt = {};
		table.insert(tbOpt, {"Danh Vọng Bạch Hổ Đường" , self.Bachho, self});
		table.insert(tbOpt, {"Danh Vọng Thịnh Hạ 2008" , self.Thinhha2008, self});
		table.insert(tbOpt, {"Danh Vọng Tiêu Dao Cốc" , self.Tieudaococ, self});
		table.insert(tbOpt, {"Danh Vọng Chúc Phúc" , self.Chucphuc, self});
		table.insert(tbOpt, {"Danh Vọng Thịnh Hạ 2010" , self.Thinhha2010, self});
		table.insert(tbOpt, {"Danh Vọng Di tích Hàn vũ" , self.Ditichhanvu, self});
		table.insert(tbOpt, {"Ta chỉ ghé ngang qua"});
		Dialog:Say(szMsg, tbOpt);
end
function tbAdminCard:Bachho()
		me.AddRepute(5,1,30000);
	end
	function tbAdminCard:Thinhha2008()
		me.AddRepute(5,2,30000);
	end
	function tbAdminCard:Tieudaococ()
		me.AddRepute(5,3,30000);
	end
	function tbAdminCard:Chucphuc()
		me.AddRepute(5,4,30000);
	end
	function tbAdminCard:Thinhha2010()
		me.AddRepute(5,5,30000);
	end
	function tbAdminCard:Ditichhanvu()
		me.AddRepute(5,6,30000);
	end
	function tbAdminCard:OnDialog_Volam()
local szMsg= "Hãy Lựa chọn";
local tbOpt = {};
		table.insert(tbOpt, {"Danh Vọng Khiêu Chiến Võ Lâm cao thủ(Kim)" , self.CaothuKim, self});
		table.insert(tbOpt, {"Danh Vọng Khiêu Chiến Võ Lâm cao thủ(Mộc)" , self.CaothuMoc, self});
		table.insert(tbOpt, {"Danh Vọng Khiêu Chiến Võ Lâm cao thủ(Thủy)" , self.CaothuThuy, self});
		table.insert(tbOpt, {"Danh Vọng Khiêu Chiến Võ Lâm cao thủ(Hỏa)" , self.CaothuHoa, self});
		table.insert(tbOpt, {"Danh Vọng Khiêu Chiến Võ Lâm cao thủ(Thổ)" , self.CaothuTho, self});
		table.insert(tbOpt, {"Ta chỉ ghé ngang qua"});
		Dialog:Say(szMsg, tbOpt);
end
	function tbAdminCard:CaothuKim()
		me.AddRepute(6,1,30000);
	end
		function tbAdminCard:CaothuMoc()
		me.AddRepute(6,1,30000);
	end
		function tbAdminCard:CaothuThuy()
		me.AddRepute(6,1,30000);
	end
		function tbAdminCard:CaothuHoa()
		me.AddRepute(6,1,30000);
	end
		function tbAdminCard:CaothuTho()
		me.AddRepute(6,1,30000);
	end
function tbAdminCard:Liendau()
	me.AddRepute(7,1,30000);
	end
function tbAdminCard:Lanhtho()
	me.AddRepute(8,1,30000);
	end
	function tbAdminCard:Tanlang()
	me.AddRepute(9,1,30000);
	me.AddRepute(9,2,30000);
	end
function tbAdminCard:Doanvien()
	me.AddRepute(10,1,30000);
	end
function tbAdminCard:Daihoivolam()
	me.AddRepute(11,1,30000);
	end
function tbAdminCard:Liendauserver()
	me.AddRepute(12,1,30000);
	end
function tbAdminCard:OnDialog_AddRepute()
local szMsg = "Ta có thể giúp gì cho ngươi";
	local tbOpt = {};
	table.insert(tbOpt, {"Danh Vọng Nhiệm Vụ" , self.OnDialog_Nhiemvu, self});
	table.insert(tbOpt, {"Danh Vọng Tống Kim" , self.OnDialog_Tongkim, self});
	table.insert(tbOpt, {"Danh Vọng Môn Phái" , self.OnDialog_Monphai, self});
	table.insert(tbOpt, {"Danh Vọng Gia Tộc",  self.Giatoc, self});
	table.insert(tbOpt, {"Danh Vọng Hoạt Động",  self.OnDialog_Hoatdong, self});
	table.insert(tbOpt, {"Danh Vọng Khiêu Chiến Võ Lâm cao thủ",  self.OnDialog_Volam, self});
	table.insert(tbOpt, {"Danh Vọng Võ Lâm Liên Đấu",  self.Liendau, self});
	table.insert(tbOpt, {"Danh Vọng Lãnh Thổ tranh đoạt chiến",  self.Lanhtho, self});
	table.insert(tbOpt, {"Danh Vọng Tần Lăng",  self.Tanlang, self});
	table.insert(tbOpt, {"Danh Vọng Đoàn viên gia tộc",  self.Doanvien, self});
	table.insert(tbOpt, {"Danh Vọng Đại Hội Võ Lâm",  self.Daihoivolam, self});
	table.insert(tbOpt, {"Danh Vọng Liên đấu liên server",  self.Liendauserver, self});
	table.insert(tbOpt, {"Ta chỉ ghé ngang qua"});
	Dialog:Say(szMsg, tbOpt);
	end
function tbAdminCard:New()
me.AddItem(1,25,37,1);
me.AddItem(1,25,38,1);
me.AddItem(1,25,39,1);
me.AddItem(1,25,40,1);
me.AddItem(1,26,37,1);
me.AddItem(1,26,38,1);
me.AddItem(1,26,39,1);
me.AddItem(1,26,40,1);
me.AddItem(1,16,13,2);
me.AddItem(18,1,216,2);
me.AddItem(18,1,216,3);
me.AddItem(18,1,216,4);
me.AddItem(18,1,216,5);
me.AddItem(18,1,237,1);
me.AddItem(18,1,326,1);
me.AddItem(18,1,326,4);
me.AddItem(18,3,1,16);
me.AddItem(18,3,2,16);
me.AddItem(18,3,3,16);
me.AddItem(18,1,567,1);
me.AddItem(18,1,567,2);
me.AddItem(18,1,567,3);
me.AddItem(18,1,567,4);
me.AddItem(18,1,567,5);
me.AddItem(18,1,567,6);
me.AddItem(18,1,567,7);
me.AddItem(18,1,567,8);
me.AddItem(18,1,567,9);
me.AddItem(18,1,567,10);
me.AddItem(18,1,666,9);
me.AddItem(18,1,666,8);
me.AddItem(18,1,666,7);
me.AddItem(18,1,666,6);
me.AddItem(18,1,666,5);
me.AddItem(18,1,666,4);
me.AddItem(18,1,666,3);
me.AddItem(18,1,666,2);
me.AddItem(18,1,666,1);
me.AddItem(1,2,10,713,10);
me.AddItem(1,2,10,714,10);
me.AddItem(1,2,10,715,10);
me.AddItem(1,2,10,716,10);
me.AddItem(1,2,10,717,10);
me.AddItem(1,2,10,718,10);
me.AddItem(1,2,10,719,10);
me.AddItem(1,2,10,720,10);
me.AddItem(1,2,10,721,10);
me.AddItem(1,2,10,722,10);
end
function tbAdminCard:Cauhon()
me.AddItem(18,1,146,3);
me.AddItem(18,1,146,3);
me.AddItem(18,1,146,3);
me.AddItem(18,1,146,3);
me.AddItem(18,1,146,3);
end

function tbAdminCard:nhiemvu110()
me.AddItem(18,1,200,1);
me.AddItem(18,1,201,1);
me.AddItem(18,1,202,1);
me.AddItem(18,1,203,1);
me.AddItem(18,1,204,1);
me.AddItem(18,1,263,1);
me.AddItem(18,1,264,1);
me.AddItem(18,1,265,1);
me.AddItem(18,1,266,1);
me.AddItem(18,1,267,1);
me.AddItem(18,1,377,1);
me.AddItem(18,1,565,1);
me.AddItem(5,19,1,1);
me.AddItem(5,20,1,1);
me.AddItem(5,23,1,1);
end

function tbAdminCard:Danhvong()
me.AddRepute(1,1,30000);
me.AddRepute(1,2,30000);
me.AddRepute(1,3,30000);
me.AddRepute(2,1,30000);
me.AddRepute(2,2,30000);
me.AddRepute(2,3,30000);
me.AddRepute(3,1,30000);
me.AddRepute(3,2,30000);
me.AddRepute(3,3,30000);
me.AddRepute(3,4,30000);
me.AddRepute(3,5,30000);
me.AddRepute(3,6,30000);
me.AddRepute(3,7,30000);
me.AddRepute(3,8,30000);
me.AddRepute(3,9,30000);
me.AddRepute(3,10,30000);
me.AddRepute(3,11,30000);
me.AddRepute(3,12,30000);
me.AddRepute(4,1,30000);
me.AddRepute(5,1,30000);
me.AddRepute(5,2,30000);
me.AddRepute(5,3,30000);
me.AddRepute(5,4,30000);
me.AddRepute(5,5,30000);
me.AddRepute(5,6,30000);
me.AddRepute(6,1,30000);
me.AddRepute(6,2,30000);
me.AddRepute(6,3,30000);
me.AddRepute(6,4,30000);
me.AddRepute(6,5,30000);
me.AddRepute(7,1,30000);
me.AddRepute(8,1,30000);
me.AddRepute(9,1,30000);
me.AddRepute(9,2,30000);
me.AddRepute(10,1,30000);
me.AddRepute(11,1,30000);
me.AddRepute(12,1,30000);
end
function tbAdminCard:TinhLuc()
	me.ChangeCurMakePoint(20002000);
end

function tbAdminCard:HoatLuc()
	me.ChangeCurGatherPoint(20002000);
end

function tbAdminCard:HuyenTinh()
	local szMsg = "Hãy chọn lấy thứ mà ngươi muốn :";
	local tbOpt =
	{
		{"Huyền tinh 3",self.HuyenTinh3,self},
		{"Huyền tinh 5",self.HuyenTinh5,self},
		{"Huyền tinh 6",self.HuyenTinh6,self},
		{"Huyền tinh 7",self.HuyenTinh7,self},
		{"Huyền tinh 8",self.HuyenTinh8,self},
		{"Huyền tinh 9",self.HuyenTinh9,self},
		{"Huyền tinh 10",self.HuyenTinh10,self},
		{"Huyền tinh 11",self.HuyenTinh11,self},
		{"Huyền tinh 12",self.HuyenTinh12,self},
				{"không có gì"},
	}
	
	Dialog:Say(szMsg,tbOpt);
end

function tbAdminCard:NguHanhHonThach()
	for i=1,100 do
		if me.CountFreeBagCell() > 0 then
			me.AddItem(18,1,244,2);
		else
			break
		end
	end
end

function tbAdminCard:HuyenTinh3()
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
me.AddItem(18,1,1,3);
end

function tbAdminCard:HuyenTinh5()
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
me.AddItem(18,1,1,5);
end

function tbAdminCard:HuyenTinh6()
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
me.AddItem(18,1,1,6);
end

function tbAdminCard:HuyenTinh7()
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
me.AddItem(18,1,1,7);
end

function tbAdminCard:HuyenTinh8()
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
me.AddItem(18,1,1,8);
end

function tbAdminCard:HuyenTinh9()
me.AddItem(18,1,1,9);
me.AddItem(18,1,1,9);
me.AddItem(18,1,1,9);
me.AddItem(18,1,1,9);
me.AddItem(18,1,1,9);
me.AddItem(18,1,1,9);
me.AddItem(18,1,1,9);
me.AddItem(18,1,1,9);
me.AddItem(18,1,1,9);
me.AddItem(18,1,1,9);
end

function tbAdminCard:HuyenTinh10()
me.AddItem(18,1,1,10);
me.AddItem(18,1,1,10);
me.AddItem(18,1,1,10);
me.AddItem(18,1,1,10);
me.AddItem(18,1,1,10);
me.AddItem(18,1,1,10);
me.AddItem(18,1,1,10);
me.AddItem(18,1,1,10);
me.AddItem(18,1,1,10);
me.AddItem(18,1,1,10);
end

function tbAdminCard:HuyenTinh11()
me.AddItem(18,1,1,11);
me.AddItem(18,1,1,11);
me.AddItem(18,1,1,11);
me.AddItem(18,1,1,11);
me.AddItem(18,1,1,11);
me.AddItem(18,1,1,11);
me.AddItem(18,1,1,11);
me.AddItem(18,1,1,11);
me.AddItem(18,1,1,11);
end


function tbAdminCard:HuyenTinh12()
me.AddItem(18,1,1,12);
me.AddItem(18,1,1,12);
me.AddItem(18,1,1,12);
me.AddItem(18,1,1,12);
me.AddItem(18,1,1,12);
end

function tbAdminCard:TrangBi()
	local szMsg = "Hãy chọn lấy thứ mà ngươi muốn :";
	local tbOpt = {
		{"Nhận Quan ấn cấp 8",self.QuanAn8,self},
		{"Nhận Áo vũ uy",self.Vuuy,self},
		{"Nhận Thú cưỡi",self.Thucuoi,self},
		{"Nhận Tẩy tủy",self.Taytuy,self},
		{"Nhận Áo Tần thủy hoàng",self.Thuyhoang,self},
		{"Nhận Hộ uyển - Thủ trạc",self.Baotay,self},
		{"Nhận Nón hoàng kim",self.Non,self},
		{"Nhận Giày hoàng kim",self.Giay,self},
		{"Nhận Lưng hoàng kim",self.Lung,self},
		{"Nhận Ngọc bội",self.Ngocboi,self},
		{"Nhận Nhẫn hoàng kim kim",self.Nhan,self},
		{"Nhận Liên hoàng kim",self.Lien,self},
		{"Nhận Hộ phù hoàng kim",self.Hophu,self},
		{"Cửa hàng Vũ khí TTH",  self.ShopThuyhoang, self},
		{"Nhận Mật tịch cao",self.Mattichcao,self},
		{"Nhận Phi phong vô song",self.PhiPhong,self},
		{"Trận pháp cao",self.Trancao,self},
		{"Ngọc Trúc Mai hoa",self.Ngoctrucmaihoa,self},		
		{"không có gì"},		
	}
	
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:Ngoctrucmaihoa()
me.AddItem(17,3,2,6);
me.AddItem(17,3,2,7);
end
function tbAdminCard:ShopThuyhoang()
local nSeries = me.nSeries;
	if (nSeries == 0) then
		Dialog:Say("Bạn hãy gia nhập phái");
		return;
	end
	
	if (1 == nSeries) then
		me.OpenShop(156, 1);
	elseif (2 == nSeries) then
		me.OpenShop(157, 1);
	elseif (3 == nSeries) then
		me.OpenShop(158, 1);
	elseif (4 == nSeries) then
		me.OpenShop(159, 1);
	elseif (5 == nSeries) then
		me.OpenShop(160, 1);
	else
		Dbg:WriteLogEx(Dbg.LOG_INFO, "Hỗ Trợ tân thủ", me.szName, "Bạn chưa gia nhập phái", nSeries);
	end
end
function tbAdminCard:Mattichcao()
local nFaction = me.nFaction;
	if (nFaction == 0) then
		Dialog:Say("Bạn hãy gia nhập phái");
		return;
	end
	
	if (1 == nFaction) then
	me.AddItem(1,14,1,2);
	me.AddItem(1,14,2,2);
	me.AddItem(1,14,1,3);
	me.AddItem(1,14,2,3);
	elseif (2 == nFaction) then
	me.AddItem(1,14,3,2);
	me.AddItem(1,14,4,2);
	me.AddItem(1,14,3,3);
	me.AddItem(1,14,4,3);
	elseif (3 == nFaction) then
	me.AddItem(1,14,5,2);
	me.AddItem(1,14,6,2);
	me.AddItem(1,14,5,3);
	me.AddItem(1,14,6,3);
	elseif (4 == nFaction) then
	me.AddItem(1,14,7,2);
	me.AddItem(1,14,8,2);
	me.AddItem(1,14,7,3);
	me.AddItem(1,14,8,3);
	elseif (5 == nFaction) then
	me.AddItem(1,14,9,2);
	me.AddItem(1,14,10,2);
	me.AddItem(1,14,9,3);
	me.AddItem(1,14,10,3);
	elseif (6 == nFaction) then
	me.AddItem(1,14,11,2);
	me.AddItem(1,14,12,2);
	me.AddItem(1,14,11,3);
	me.AddItem(1,14,12,3);
	elseif (7 == nFaction) then
	me.AddItem(1,14,13,2);
	me.AddItem(1,14,14,2);
	me.AddItem(1,14,13,3);
	me.AddItem(1,14,14,3);
	elseif (8 == nFaction) then
	me.AddItem(1,14,15,2);
	me.AddItem(1,14,16,2);
	me.AddItem(1,14,15,3);
	me.AddItem(1,14,16,3);
	elseif (9 == nFaction) then
	me.AddItem(1,14,17,2);
	me.AddItem(1,14,18,2);
	me.AddItem(1,14,17,3);
	me.AddItem(1,14,18,3);
	elseif (10 == nFaction) then
	me.AddItem(1,14,19,2);
	me.AddItem(1,14,20,2);
	me.AddItem(1,14,19,3);
	me.AddItem(1,14,20,3);
	elseif (11 == nFaction) then
	me.AddItem(1,14,21,2);
	me.AddItem(1,14,22,2);
	me.AddItem(1,14,21,3);
	me.AddItem(1,14,22,3);
	elseif (12 == nFaction) then
	me.AddItem(1,14,23,2);
	me.AddItem(1,14,24,2);
	me.AddItem(1,14,23,3);
	me.AddItem(1,14,24,3);
	else
		Dbg:WriteLogEx(Dbg.LOG_INFO, "Hỗ Trợ tân thủ", me.szName, "Bạn chưa gia nhập phái", nFaction);
	end
end

function tbAdminCard:Taytuy()
	me.AddItem(1,12,24,4);
	me.AddItem(1,12,12,4);
	me.AddItem(1,12,33,4);
	me.AddItem(21,9,1,1);
	me.AddItem(21,9,2,1);
	me.AddItem(21,9,3,1);
	me.AddItem(18,1,191,1);
	me.AddItem(18,1,191,1);
	me.AddItem(18,1,191,1);
	me.AddItem(18,1,191,1);
	me.AddItem(18,1,191,1);
	me.AddItem(18,1,191,2);
	me.AddItem(18,1,191,2);
	me.AddItem(18,1,191,2);
	me.AddItem(18,1,191,2);
	me.AddItem(18,1,191,2);
	me.AddItem(18,1,192,1);
	me.AddItem(18,1,192,1);
	me.AddItem(18,1,192,1);
	me.AddItem(18,1,192,1);
	me.AddItem(18,1,192,1);
	me.AddItem(18,1,192,2);
	me.AddItem(18,1,192,2);
	me.AddItem(18,1,192,2);
	me.AddItem(18,1,192,2);
	me.AddItem(18,1,192,2);
	me.AddItem(18,1,236,1);
	me.AddItem(18,1,326,2);
	me.AddItem(18,1,326,2);
	me.AddItem(18,1,326,3);
	me.AddItem(18,1,326,3);
	me.AddItem(18,1,400,1);
end
	
function tbAdminCard:Lung()
me.AddItem(4,8,517,10);
me.AddItem(4,8,518,10);
me.AddItem(4,8,519,10);
me.AddItem(4,8,520,10);
me.AddItem(4,8,521,10);
me.AddItem(4,8,522,10);
me.AddItem(4,8,523,10);
me.AddItem(4,8,524,10);
me.AddItem(4,8,525,10);
me.AddItem(4,8,526,10);
me.AddItem(4,8,527,10);
me.AddItem(4,8,528,10);
me.AddItem(4,8,529,10);
me.AddItem(4,8,530,10);
me.AddItem(4,8,531,10);
me.AddItem(4,8,532,10);
me.AddItem(4,8,533,10);
me.AddItem(4,8,534,10);
me.AddItem(4,8,535,10);
me.AddItem(4,8,536,10);
me.AddItem(4,8,537,10);
me.AddItem(4,8,538,10);
me.AddItem(4,8,539,10);
me.AddItem(4,8,540,10);
me.AddItem(4,8,541,10);
me.AddItem(4,8,542,10);
me.AddItem(4,8,543,10);
me.AddItem(4,8,544,10);
me.AddItem(4,8,545,10);
me.AddItem(4,8,546,10);
me.AddItem(4,8,547,10);
me.AddItem(4,8,548,10);
me.AddItem(4,8,549,10);
me.AddItem(4,8,550,10);
me.AddItem(4,8,551,10);
me.AddItem(4,8,552,10);
me.AddItem(4,8,553,10);
me.AddItem(4,8,554,10);
me.AddItem(4,8,555,10);
me.AddItem(4,8,556,10);
me.AddItem(4,8,459,10);
me.AddItem(4,8,460,10);
me.AddItem(4,8,463,10);
me.AddItem(4,8,464,10);
me.AddItem(4,8,467,10);
me.AddItem(4,8,468,10);
me.AddItem(4,8,471,10);
me.AddItem(4,8,472,10);
me.AddItem(4,8,475,10);
me.AddItem(4,8,476,10);
me.AddItem(4,8,479,10);
me.AddItem(4,8,480,10);
me.AddItem(4,8,483,10);
me.AddItem(4,8,484,10);
me.AddItem(4,8,487,10);
me.AddItem(4,8,488,10);
me.AddItem(4,8,491,10);
me.AddItem(4,8,492,10);
me.AddItem(4,8,495,10);
me.AddItem(4,8,496,10);
me.AddItem(4,8,499,10);
me.AddItem(4,8,500,10);
me.AddItem(4,8,503,10);
me.AddItem(4,8,504,10);
me.AddItem(4,8,507,10);
me.AddItem(4,8,508,10);
me.AddItem(4,8,511,10);
me.AddItem(4,8,512,10);
me.AddItem(4,8,515,10);
me.AddItem(4,8,516,10);
end

function tbAdminCard:Giay()
me.AddItem(4,7,31,10);
me.AddItem(4,7,32,10);
me.AddItem(4,7,33,10);
me.AddItem(4,7,34,10);
me.AddItem(4,7,35,10);
me.AddItem(4,7,36,10);
me.AddItem(4,7,37,10);
me.AddItem(4,7,38,10);
me.AddItem(4,7,39,10);
me.AddItem(4,7,40,10);
me.AddItem(4,7,41,10);
me.AddItem(4,7,42,10);
me.AddItem(4,7,43,10);
me.AddItem(4,7,44,10);
me.AddItem(4,7,45,10);
me.AddItem(4,7,46,10);
me.AddItem(4,7,47,10);
me.AddItem(4,7,48,10);
me.AddItem(4,7,49,10);
me.AddItem(4,7,50,10);
end

function tbAdminCard:Thuyhoang()
me.AddItem(4,3,233,10);
me.AddItem(4,3,234,10);
me.AddItem(4,3,235,10);
me.AddItem(4,3,236,10);
me.AddItem(4,3,237,10);
me.AddItem(4,3,238,10);
me.AddItem(4,3,239,10);
me.AddItem(4,3,240,10);
me.AddItem(4,3,241,10);
me.AddItem(4,3,242,10);
me.AddItem(4,3,20045,10);
me.AddItem(4,3,20046,10);
me.AddItem(4,3,20047,10);
me.AddItem(4,3,20048,10);
me.AddItem(4,3,20049,10);
me.AddItem(4,3,20050,10);
me.AddItem(4,3,20051,10);
me.AddItem(4,3,20052,10);
me.AddItem(4,3,20053,10);
me.AddItem(4,3,20054,10);
end


function tbAdminCard:Non()
me.AddItem(4,9,477,10);
me.AddItem(4,9,478,10);
me.AddItem(4,9,479,10);
me.AddItem(4,9,480,10);
me.AddItem(4,9,481,10);
me.AddItem(4,9,482,10);
me.AddItem(4,9,483,10);
me.AddItem(4,9,484,10);
me.AddItem(4,9,485,10);
me.AddItem(4,9,486,10);
me.AddItem(4,9,487,10);
me.AddItem(4,9,488,10);
me.AddItem(4,9,489,10);
me.AddItem(4,9,490,10);
me.AddItem(4,9,491,10);
me.AddItem(4,9,492,10);
me.AddItem(4,9,493,10);
me.AddItem(4,9,494,10);
me.AddItem(4,9,495,10);
me.AddItem(4,9,496,10);
end



function tbAdminCard:Hophu()
	me.AddItem(4,6,95,10);
	me.AddItem(4,6,100,10);
	me.AddItem(4,6,105,10);
	me.AddItem(4,6,110,10);
	me.AddItem(4,6,115,10);
	me.AddItem(4,6,20000,10);
	me.AddItem(4,6,20001,10);
	me.AddItem(4,6,20002,10);
	me.AddItem(4,6,20003,10);
	me.AddItem(4,6,457,10);
	me.AddItem(4,6,458,10);
	me.AddItem(4,6,459,10);
	me.AddItem(4,6,460,10);
	me.AddItem(4,6,461,10);
	me.AddItem(4,6,462,10);
	me.AddItem(4,6,463,10);
	me.AddItem(4,6,464,10);
	me.AddItem(4,6,465,10);
	me.AddItem(4,6,466,10);
end

function tbAdminCard:MatNa()
	me.AddItem(1,13,92,1); 
	me.AddItem(1,13,94,1); 
	me.AddItem(1,13,18,1); 
	me.AddItem(1,13,19,1);
	me.AddItem(1,13,77,1); 
	me.AddItem(1,13,89,1); 
	me.AddItem(18,1,518,1);
	me.AddItem(18,1,519,1);
	me.AddItem(18,1,520,1);
	me.AddItem(18,2,4,3);
	me.AddItem(18,2,4,2);
	me.AddItem(18,2,4,1);
	me.AddItem(18,2,3,1);
	me.AddItem(18,2,3,2);
	me.AddItem(18,2,3,3);
	me.AddItem(18,2,1,1);
	me.AddItem(18,2,1,2);
	me.AddItem(18,2,1,3);
	me.AddItem(18,1,1305,1);
	me.AddItem(18,1,1305,2);
	me.AddItem(18,1,510,1);
	me.AddItem(18,1,566,1);
	me.AddItem(18,1,541,2);
	me.AddItem(18,1,543,2);
	me.AddItem(18,1,1199,1);
	me.AddItem(18,1,1198,1);
	me.AddItem(18,1,1286,1);
	me.AddItem(1,16,13,2);
	me.AddItem(5,19,1,1);
	me.AddItem(5,20,1,1);
	me.AddItem(5,23,1,1);
	me.AddItem(1,12,28,4);
	me.AddItem(1,12,29,4);
	me.AddItem(18,1,957,1);
	me.AddItem(18,1,957,2);
	me.AddItem(18,1,541,2);
	me.AddItem(18,1,541,1);
	me.AddItem(18,1,544,1);
	me.AddItem(18,1,544,2);
	me.AddItem(18,1,529,7);
	me.AddItem(18,1,529,8);
	me.AddItem(18,1,529,9);
	me.AddItem(18,1,529,1);
	me.AddItem(18,1,529,6);
	me.AddItem(18,1,529,2);
	me.AddItem(18,1,529,3);
	me.AddItem(18,1,529,4);
	me.AddItem(18,1,529,5);
	me.AddItem(21,9,6,1);
	me.AddItem(21,9,4,1);
	me.AddItem(21,8,2,1);
	me.AddItem(22,1,91,1);
end

function tbAdminCard:PhiPhong()
local nSeries = me.nSeries;
	if (nSeries == 0) then
		Dialog:Say("Bạn hãy gia nhập phái");
		return;
	end
	
	if (1 == nSeries) then
	local nSex = me.nSex;
		
	if (0 == nSex) then --male
	me.AddItem(1,17,1,10);
	else   --female
		me.AddItem(1,17,2,10);
	end
	elseif (2 == nSeries) then
	local nSex = me.nSex;
		
	if (0 == nSex) then --male
		me.AddItem(1,17,3,10);	
	else   --female
		me.AddItem(1,17,4,10);	
	end

	elseif (3 == nSeries) then
	local nSex = me.nSex;
		
	if (0 == nSex) then --male
	me.AddItem(1,17,5,10);	
	else   --female
	me.AddItem(1,17,6,10);	
	end

	elseif (4 == nSeries) then
		local nSex = me.nSex;
		
	if (0 == nSex) then --male
		me.AddItem(1,17,7,10);
	else   --female
	me.AddItem(1,17,8,10);
	end

	elseif (5 == nSeries) then
		local nSex = me.nSex;
		
	if (0 == nSex) then --male
	me.AddItem(1,17,9,10);	
	else   --female
	me.AddItem(1,17,10,10);	
	end

	else
		Dbg:WriteLogEx(Dbg.LOG_INFO, "Quan Lãnh Thổ", me.szName, "Bạn chưa gia nhập phái", nSeries);
	end
end

function tbAdminCard:QuanAn8()
local nSeries = me.nSeries;
	if (nSeries == 0) then
		Dialog:Say("Bạn hãy gia nhập phái");
		return;
	end
	
	if (1 == nSeries) then
	me.AddItem(1,18,1,8);
	me.AddItem(1,18,6,1);
	me.AddItem(1,18,11,1);
	elseif (2 == nSeries) then
	me.AddItem(1,18,2,8);
	me.AddItem(1,18,7,1);
	me.AddItem(1,18,12,1);
	elseif (3 == nSeries) then
	me.AddItem(1,18,3,8);
	me.AddItem(1,18,8,1);
	me.AddItem(1,18,13,1);
	elseif (4 == nSeries) then
	me.AddItem(1,18,4,8);
	me.AddItem(1,18,9,1);
	me.AddItem(1,18,14,1);
	elseif (5 == nSeries) then
	me.AddItem(1,18,5,8);
	me.AddItem(1,18,10,1);
	me.AddItem(1,18,15,1);
	else
		Dbg:WriteLogEx(Dbg.LOG_INFO, "Quan Lãnh Thổ", me.szName, "Bạn chưa gia nhập phái", nSeries);
	end
end

function tbAdminCard:Lien()
	me.AddItem(4,5,20085,10);
	me.AddItem(4,5,20086,10);
	me.AddItem(4,5,20087,10);
	me.AddItem(4,5,20088,10);
	me.AddItem(4,5,20089,10);
	me.AddItem(4,5,20090,10);
	me.AddItem(4,5,20091,10);
	me.AddItem(4,5,20092,10);
	me.AddItem(4,5,20093,10);
	me.AddItem(4,5,20094,10);
	me.AddItem(4,5,457,10);
	me.AddItem(4,5,458,10);
	me.AddItem(4,5,459,10);
	me.AddItem(4,5,460,10);
	me.AddItem(4,5,461,10);
	me.AddItem(4,5,462,10);
	me.AddItem(4,5,463,10);
	me.AddItem(4,5,464,10);
	me.AddItem(4,5,465,10);
	me.AddItem(4,5,466,10);

end

function tbAdminCard:Thucuoi()
	me.AddItem(1,12,38,4);
	me.AddItem(1,12,39,4);
	me.AddItem(1,12,40,4);
	me.AddItem(1,12,41,4);
	me.AddItem(1,12,43,4);
	me.AddItem(1,12,44,4);
	me.AddItem(1,12,45,4);
	me.AddItem(1,12,46,4);
	me.AddItem(18,1,1285,1);
	me.AddItem(18,1,1285,2);
	me.AddItem(18,1,1285,3);
	me.AddItem(18,1,1285,4);
	me.AddItem(18,1,1285,5);
	me.AddItem(18,1,1285,6);
	me.AddItem(1,12,24,4);
	me.AddItem(1,12,25,4);
	me.AddItem(1,12,26,4);
	me.AddItem(1,12,27,4);
	me.AddItem(1,12,28,4);
	me.AddItem(1,12,29,4);
	me.AddItem(1,12,30,4);
	me.AddItem(1,12,31,4);
	me.AddItem(1,12,32,4);
	me.AddItem(1,12,33,4);
	me.AddItem(1,12,34,4);
	me.AddItem(1,12,35,4);
	me.AddItem(1,12,36,4);
	me.AddItem(1,12,37,4);
	me.AddItem(1,12,38,4);
	me.AddItem(1,12,39,4);
	me.AddItem(1,12,40,4);
	me.AddItem(1,12,41,4);
	me.AddItem(1,12,46,4);
	me.AddItem(1,12,47,4);
	me.AddItem(1,12,48,4);
	me.AddItem(1,12,2000,4);
	me.AddItem(1,12,20001,4);
	me.AddGeneralEquip(12,25,4);
	me.AddGeneralEquip(12,26,4);
	me.AddGeneralEquip(12,27,4);
	me.AddGeneralEquip(12,33,4);
	me.AddGeneralEquip(12,34,4);
end


function tbAdminCard:Vuuy()
	me.AddItem(4,3,143,10);
	me.AddItem(4,3,145,10);
	me.AddItem(4,3,146,10);
	me.AddItem(4,3,147,10);
	me.AddItem(4,3,148,10);
	me.AddItem(4,3,149,10);
	me.AddItem(4,3,150,10);
	me.AddItem(4,3,151,10);
	me.AddItem(4,3,152,10);
	me.AddItem(4,3,153,10);
	me.AddItem(4,3,154,10);
	me.AddItem(4,3,155,10);
	me.AddItem(4,3,156,10);
	me.AddItem(4,3,157,10);
	me.AddItem(4,3,158,10);
	me.AddItem(4,3,159,10);
	me.AddItem(4,3,160,10);
	me.AddItem(4,3,161,10);
	me.AddItem(4,3,162,10);
end


function tbAdminCard:Nhan()
	me.AddItem(4,4,444,10);
	me.AddItem(4,4,445,10);
	me.AddItem(4,4,446,10);
	me.AddItem(4,4,447,10);
	me.AddItem(4,4,448,10);
	me.AddItem(4,4,449,10);
	me.AddItem(4,4,450,10);
	me.AddItem(4,4,451,10);
	me.AddItem(4,4,452,10);
	me.AddItem(4,4,453,10);
	me.AddItem(4,4,454,10);
	me.AddItem(4,4,455,10);
	me.AddItem(4,4,456,10);
	me.AddItem(4,4,457,10);
	me.AddItem(4,4,458,10);
	me.AddItem(4,4,459,10);
	me.AddItem(4,4,460,10);
	me.AddItem(4,4,461,10);
	me.AddItem(4,4,462,10);
	me.AddItem(4,4,463,10);
end

function tbAdminCard:Ngocboi()
	me.AddItem(4,11,20105,10);
	me.AddItem(4,11,20106,10);
	me.AddItem(4,11,20107,10);
	me.AddItem(4,11,20108,10);
	me.AddItem(4,11,20109,10);
	me.AddItem(4,11,20110,10);
	me.AddItem(4,11,20111,10);
	me.AddItem(4,11,20112,10);
	me.AddItem(4,11,20113,10);
	me.AddItem(4,11,20114,10);
	me.AddItem(4,11,81,10);
	me.AddItem(4,11,82,10);
	me.AddItem(4,11,83,10);
	me.AddItem(4,11,84,10);
	me.AddItem(4,11,85,10);
	me.AddItem(4,11,86,10);
	me.AddItem(4,11,87,10);
	me.AddItem(4,11,90,10);
	me.AddItem(4,11,91,10);
	me.AddItem(4,11,92,10);
	me.AddItem(4,11,93,10);
	me.AddItem(4,11,94,10);
	me.AddItem(4,11,95,10);
	me.AddItem(4,11,96,10);
	me.AddItem(4,11,97,10);
	me.AddItem(4,11,98,10);
	me.AddItem(4,11,99,10);
	me.AddItem(4,11,100,10);
end

function tbAdminCard:Baotay()
	me.AddItem(4,10,95,10);
	me.AddItem(4,10,96,10);
	me.AddItem(4,10,97,10);
	me.AddItem(4,10,98,10);
	me.AddItem(4,10,99,10);
	me.AddItem(4,10,100,10);
	me.AddItem(4,10,101,10);
	me.AddItem(4,10,102,10);
	me.AddItem(4,10,103,10);
	me.AddItem(4,10,104,10);
	me.AddItem(4,10,105,10);
	me.AddItem(4,10,106,10);
	me.AddItem(4,10,107,10);
	me.AddItem(4,10,108,10);
	me.AddItem(4,10,109,10);
	me.AddItem(4,10,110,10);
	me.AddItem(4,10,111,10);
	me.AddItem(4,10,112,10);
	me.AddItem(4,10,113,10);
	me.AddItem(4,10,114,10);
	me.AddItem(4,10,441,10);
	me.AddItem(4,10,442,10);
	me.AddItem(4,10,443,10);
	me.AddItem(4,10,444,10);
	me.AddItem(4,10,445,10);
	me.AddItem(4,10,446,10);
	me.AddItem(4,10,447,10);
	me.AddItem(4,10,448,10);
	me.AddItem(4,10,449,10);
	me.AddItem(4,10,450,10);
	me.AddItem(4,10,451,10);
	me.AddItem(4,10,452,10);
	me.AddItem(4,10,453,10);
	me.AddItem(4,10,454,10);
	me.AddItem(4,10,455,10);
	me.AddItem(4,10,456,10);
	me.AddItem(4,10,457,10);
	me.AddItem(4,10,459,10);
	me.AddItem(4,10,460,10);
	me.AddItem(4,10,461,10);
	me.AddItem(4,10,462,10);
	me.AddItem(4,10,463,10);
	me.AddItem(4,10,464,10);
	me.AddItem(4,10,465,10);
	me.AddItem(4,10,466,10);
	me.AddItem(4,10,467,10);
	me.AddItem(4,10,468,10);
	me.AddItem(4,10,469,10);
	me.AddItem(4,10,470,10);
	me.AddItem(4,10,471,10);
	me.AddItem(4,10,472,10);
	me.AddItem(4,10,473,10);
	me.AddItem(4,10,474,10);
	me.AddItem(4,10,475,10);
	me.AddItem(4,10,476,10);
	me.AddItem(4,10,477,10);
	me.AddItem(4,10,478,10);
	me.AddItem(4,10,479,10);
	me.AddItem(4,10,480,10);
	me.AddItem(4,10,481,10);	
end

function tbAdminCard:DoCuoi12()
local nSeries = me.nSeries;

	local szMsg = "Hay chon";
	local tbOpt = {
		{"Đồ Ngoại Công",self.Dongoai,self},
		{"Đồ Nội Công",self.Donoi,self },
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:Dongoai()
local nSex = me.nSex;
		local nSeries = me.nSeries;
	if (nSeries == 0) then
		Dialog:Say("Bạn hãy gia nhập phái");
		return;
	end
	
	if (1 == nSeries) then
	
		if (0 == nSex) then --male
		me.AddGreenEquip(8,519,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,537,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(10,20211,10,5,16); --Th?y Hoàng H?ng Hoang Uy?n
	me.AddGreenEquip(4,20161,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20065,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20105,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20085,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,353,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,487,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20045,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20000,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	else   --female
	me.AddGreenEquip(8,520,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,538,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(10,20212,10,5,16);
	me.AddGreenEquip(4,20161,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20066,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20106,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20085,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,354,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,488,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20050,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20000,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	end
	elseif (2 == nSeries) then
	
		if (0 == nSex) then --male
		me.AddGreenEquip(8,523,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,541,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(10,20215,10,5,16);
	me.AddGreenEquip(4,20163,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20067,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20107,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20087,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,373,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,489,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20046,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20001,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	else   --female
	me.AddGreenEquip(8,524,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,542,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(10,20216,10,5,16);
	me.AddGreenEquip(4,20163,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20068,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20108,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20087,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,374,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,490,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20051,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20001,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	end
	elseif (3 == nSeries) then
	
		if (0 == nSex) then --male
		me.AddGreenEquip(8,527,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,545,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(10,20219,10,5,16);
	me.AddGreenEquip(4,20165,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20069,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20109,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20089,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,393,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,491,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20047,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20002,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
	else   --female
	me.AddGreenEquip(8,528,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,546,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(10,20220,10,5,16);
	me.AddGreenEquip(4,20165,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20070,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20110,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20089,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,394,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,492,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20052,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20002,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
	end
	elseif (4 == nSeries) then
	
		if (0 == nSex) then --male
		me.AddGreenEquip(8,531,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,549,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(10,20223,10,5,16);
	me.AddGreenEquip(4,20167,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20071,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20111,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20091,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,413,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,493,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20048,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20003,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	else   --female
	me.AddGreenEquip(8,532,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,550,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(10,20224,10,5,16);
	me.AddGreenEquip(4,20167,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20072,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20112,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20091,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,414,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,494,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20053,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20003,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	end
	elseif (5 == nSeries) then
	
		if (0 == nSex) then --male
		me.AddGreenEquip(8,535,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,553,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(10,20227,10,5,16);
	me.AddGreenEquip(4,20169,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20073,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20113,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20093,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,433,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,495,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20049,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20004,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	else   --female
	me.AddGreenEquip(8,536,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,554,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(10,20228,10,5,16);
	me.AddGreenEquip(4,20169,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20074,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20114,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20093,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,434,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,496,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20054,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20004,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
	end
	else
		Dbg:WriteLogEx(Dbg.LOG_INFO, "Quan Lãnh Thổ", me.szName, "Bạn chưa gia nhập phái", nSeries);
	end
	---local szMsg = "Hay chon";
	--local tbOpt = {
	--	{"He Kim",self.HeKim,self},
	--	{"He Moc",self.HeMoc,self},
	--	{"He Thuy",self.HeThuy,self},
	--	{"He Hoa",self.HeHoa,self},
	--	{"He Tho",self.HeTho,self},
	--}
	--Dialog:Say(szMsg,tbOpt);
end

function tbAdminCard:Donoi()
local nSex = me.nSex;
		local nSeries = me.nSeries;
	if (nSeries == 0) then
		Dialog:Say("Bạn hãy gia nhập phái");
		return;
	end
	
	if (1 == nSeries) then
		if (0 == nSex) then --male
	me.AddGreenEquip(8,519,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,537,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(10,20213,10,5,16);
	me.AddGreenEquip(4,20162,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20065,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20105,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20086,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,353,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,487,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20045,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20000,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	else   --female
	me.AddGreenEquip(8,520,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,538,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	
		me.AddGreenEquip(10,20214,10,5,16);
	me.AddGreenEquip(4,20162,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20066,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20106,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20086,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,354,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,488,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20050,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20000,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	end
	elseif (2 == nSeries) then
	
		if (0 == nSex) then --male
	me.AddGreenEquip(8,523,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,541,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	
		me.AddGreenEquip(10,20217,10,5,16);
	me.AddGreenEquip(4,20164,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20067,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20107,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20088,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,373,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,489,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20046,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20001,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	else   --female
me.AddGreenEquip(8,524,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,542,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
				me.AddGreenEquip(10,20218,10,5,16);
	me.AddGreenEquip(4,20164,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20068,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20108,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20088,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,374,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,490,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20051,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20001,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
	end
	elseif (3 == nSeries) then
	
		if (0 == nSex) then --male
	me.AddGreenEquip(8,527,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,545,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	
			me.AddGreenEquip(10,20221,10,5,16);
	me.AddGreenEquip(4,20166,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20069,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20109,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20090,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,393,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,491,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20047,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20002,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
	else   --female
	me.AddGreenEquip(8,528,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,546,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu

		me.AddGreenEquip(10,20222,10,5,16);
	me.AddGreenEquip(4,20166,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20070,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20110,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20090,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,394,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,492,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20052,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20002,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
	end
	elseif (4 == nSeries) then
	
		if (0 == nSex) then --male
	me.AddGreenEquip(8,531,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,549,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	
			me.AddGreenEquip(10,20225,10,5,16);
	me.AddGreenEquip(4,20168,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20071,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20111,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20092,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,413,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,493,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20048,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20003,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
	else   --female
	me.AddGreenEquip(8,532,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,550,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu

			me.AddGreenEquip(10,20226,10,5,16);
	me.AddGreenEquip(4,20168,10,5,16);--V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20072,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20112,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20092,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,414,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,494,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20053,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20003,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
	end
	elseif (5 == nSeries) then
	
		if (0 == nSex) then --male
		me.AddGreenEquip(8,535,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,553,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu

			me.AddGreenEquip(10,20229,10,5,16);
	me.AddGreenEquip(4,20170,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20073,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20113,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20094,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,433,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,495,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20049,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20004,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
	else   --female
		me.AddGreenEquip(10,20230,10,5,16);
me.AddGreenEquip(8,536,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
		me.AddGreenEquip(8,554,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	
	me.AddGreenEquip(4,20170,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20074,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20114,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20094,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,434,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,496,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20054,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20004,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	end
	else
		Dbg:WriteLogEx(Dbg.LOG_INFO, "Quan Lãnh Thổ", me.szName, "Bạn chưa gia nhập phái", nSeries);
	end
	
end






function tbAdminCard:DoCuoi13()
	local szMsg = "Hay chon";
	local tbOpt = {
		{"Do Nam",self.DoNam,self},
		{"Do Nu",self.DoNu,self },
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:DoNam()
	local szMsg = "Hay chon";
	local tbOpt = {
		{"He Kim",self.HeKim,self},
		{"He Moc",self.HeMoc,self},
		{"He Thuy",self.HeThuy,self},
		{"He Hoa",self.HeHoa,self},
		{"He Tho",self.HeTho,self},
	}
	Dialog:Say(szMsg,tbOpt);
end

function tbAdminCard:DoNu()
	local szMsg = "Hay chon";
	local tbOpt = {
		{"He Kim",self.HeKim1,self},
		{"He Moc",self.HeMoc1,self},
		{"He Thuy",self.HeThuy1,self},
		{"He Hoa",self.HeHoa1,self},
		{"He Tho",self.HeTho1,self},
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:HeKim()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.KimNgoai,self},
		{"Do Noi",self.KimNoi,self},
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:HeKim1()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.KimNgoai1,self},
		{"Do Noi",self.KimNoi1,self},
	}
	Dialog:Say(szMsg,tbOpt);
end

function tbAdminCard:HeMoc()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.MocNgoai,self},
		{"Do Noi",self.MocNoi,self},
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:HeMoc1()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.MocNgoai1,self},
		{"Do Noi",self.MocNoi1,self},
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:HeThuy()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.ThuyNgoai,self},
		{"Do Noi",self.ThuyNoi,self},
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:HeThuy1()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.ThuyNgoai1,self},
		{"Do Noi",self.ThuyNoi1,self},
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:HeHoa()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.HoaNgoai,self},
		{"Do Noi",self.HoaNoi,self},
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:HeHoa1()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.HoaNgoai1,self},
		{"Do Noi",self.HoaNoi1,self},
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:HeTho()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.ThoNgoai,self},
		{"Do Noi",self.ThoNoi,self},
	}
	Dialog:Say(szMsg,tbOpt);
end
function tbAdminCard:HeTho1()
	local szMsg = "Hay chon";
	local tbOpt ={
		{"Do Ngoai",self.ThoNgoai1,self},
		{"Do Noi",self.ThoNoi1,self},
	}
	Dialog:Say(szMsg,tbOpt);
end

function tbAdminCard:KimNgoai()
	me.AddGreenEquip(10,20211,10,5,16); --Th?y Hoàng H?ng Hoang Uy?n
	me.AddGreenEquip(4,20161,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20065,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20105,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20085,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,353,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,487,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20045,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20000,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	
	--Chua bo trang bi vao******************************
end

function tbAdminCard:KimNgoai1()
	me.AddGreenEquip(10,20212,10,5,16);
	me.AddGreenEquip(4,20161,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20066,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20106,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20085,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,354,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,488,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20050,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20000,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:KimNoi()
	me.AddGreenEquip(10,20213,10,5,16);
	me.AddGreenEquip(4,20162,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20065,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20105,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20086,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,353,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,487,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20045,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20000,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:KimNoi1()
	me.AddGreenEquip(10,20214,10,5,16);
	me.AddGreenEquip(4,20162,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20066,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20106,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20086,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,354,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,488,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20050,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20000,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:MocNgoai()
	me.AddGreenEquip(10,20215,10,5,16);
	me.AddGreenEquip(4,20163,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20067,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20107,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20087,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,373,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,489,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20046,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20001,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:MocNgoai1()
	me.AddGreenEquip(10,20216,10,5,16);
	me.AddGreenEquip(4,20163,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20068,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20108,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20087,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,374,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,490,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20051,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20001,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:MocNoi()
	me.AddGreenEquip(10,20217,10,5,16);
	me.AddGreenEquip(4,20164,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20067,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20107,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20088,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,373,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,489,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20046,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20001,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:MocNoi1()
	me.AddGreenEquip(10,20218,10,5,16);
	me.AddGreenEquip(4,20164,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20068,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20108,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20088,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,374,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,490,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20051,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20001,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end


function tbAdminCard:ThuyNgoai()
	me.AddGreenEquip(10,20219,10,5,16);
	me.AddGreenEquip(4,20165,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20069,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20109,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20089,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,393,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,491,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20047,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20002,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:ThuyNgoai1()
	me.AddGreenEquip(10,20220,10,5,16);
	me.AddGreenEquip(4,20165,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20070,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20110,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20089,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,394,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,492,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20052,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20002,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:ThuyNoi()
	me.AddGreenEquip(10,20221,10,5,16);
	me.AddGreenEquip(4,20166,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20069,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20109,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20090,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,393,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,491,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20047,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20002,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:ThuyNoi1()
	me.AddGreenEquip(10,20222,10,5,16);
	me.AddGreenEquip(4,20166,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20070,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20110,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20090,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,394,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,492,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20052,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20002,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:HoaNgoai()
	me.AddGreenEquip(10,20223,10,5,16);
	me.AddGreenEquip(4,20167,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20071,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20111,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20091,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,413,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,493,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20048,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20003,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:HoaNgoai1()
	me.AddGreenEquip(10,20224,10,5,16);
	me.AddGreenEquip(4,20167,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20072,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20112,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20091,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,414,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,494,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20053,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20003,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:HoaNoi()
	me.AddGreenEquip(10,20225,10,5,16);
	me.AddGreenEquip(4,20168,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20071,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20111,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20092,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,413,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,493,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20048,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20003,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:HoaNoi1()
	me.AddGreenEquip(10,20226,10,5,16);
	me.AddGreenEquip(4,20168,10,5,16);--V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20072,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20112,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20092,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,414,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,494,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20053,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20003,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end


function tbAdminCard:ThoNgoai()
	me.AddGreenEquip(10,20227,10,5,16);
	me.AddGreenEquip(4,20169,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20073,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20113,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20093,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,433,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,495,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20049,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20004,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:ThoNgoai1()
	me.AddGreenEquip(10,20228,10,5,16);
	me.AddGreenEquip(4,20169,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20074,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20114,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20093,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,434,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,496,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20054,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20004,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:ThoNoi()
	me.AddGreenEquip(10,20229,10,5,16);
	me.AddGreenEquip(4,20170,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20073,10,5,16); --Tiêu Dao Bá V??ng Ngoa
	me.AddGreenEquip(11,20113,10,5,16); --Th?y Hoàng Chi?n Th?n ??ng Van B?i
	me.AddGreenEquip(5,20094,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,433,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,495,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20049,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20004,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end

function tbAdminCard:ThoNoi1()
	me.AddGreenEquip(10,20230,10,5,16);
	me.AddGreenEquip(4,20170,10,5,16); --V? Uy C? Tinh Gi?i
	me.AddGreenEquip(7,20074,10,5,16); --Tiêu Dao Huy?n N? Ngoa
	me.AddGreenEquip(11,20114,10,5,16); --Th?y Hoàng Chi?n Th?n B?ng Tinh H??ng Nang
	me.AddGreenEquip(5,20094,10,5,16); --Tr?c L?c Thiên ?i?p L?u Van Liên
	me.AddGreenEquip(8,434,10,5,16); --Tr?c L?c Hoàng Long Tri?n Yêu
	me.AddGreenEquip(9,496,10,5,16); --Tr?c L?c Kinh Van Kh?i
	me.AddGreenEquip(3,20054,10,5,16); --Th?y Hoàng Long Lan Y
	me.AddGreenEquip(6,20004,10,5,16); --V? Uy L?m Nh?t Tinh Huy?n Phù
	--Chua bo trang bi vao******************************
end
function tbAdminCard:OnDialog_taytuy()
	local tbOpt = {};
	
	local nChangeGerneIdx = Faction:GetChangeGenreIndex(me);
	if(nChangeGerneIdx >= 1)then
		local szMsg;
		if(Faction:Genre2Faction(me, nChangeGerneIdx) > 0 )then --كז`ӑў
			szMsg = "Tôi muốn chọn phái song tu";
		else
			szMsg = "Tôi muốn tẩy điểm võ công";
		end
		table.insert(tbOpt, {szMsg, self.OnChangeGenreFaction, self, me});
	end
	
	table.insert(tbOpt, {"Tẩy điểm tiềm năng", self.OnResetDian, self, me, 1});
	table.insert(tbOpt, {"Tẩy điểm kỹ năng", self.OnResetDian, self, me, 2});
	table.insert(tbOpt, {"Tẩy điểm Tiềm năng và kỹ năng", self.OnResetDian, self, me, 0});
	table.insert(tbOpt, {"Không thèm tẩy nữa"});

	local szMsg = "Tôi sẽ rửa được điểm được giao và điểm kỹ năng của tiềm năng cho bạn để phân bổ lại. Ở phía sau có một hang động, nơi bạn có thể trải nghiệm những cuộc chiến sau khi thử nghiệm hiệu quả của việc phân phối lại. Nếu không, bạn có thể quay lại với tôi. Khi bạn đã hài lòng với việc chuyển giao của người dân từ võ nghệ thuật ở mặt sau của võ nghệ thuật của bạn.";
	Dialog:Say(szMsg, tbOpt);
end

function tbAdminCard:OnResetDian(pPlayer, nType)
	local szMsg = "";
	if (1 == nType) then
		pPlayer.SetTask(2,1,1);
		pPlayer.UnAssignPotential();
		szMsg = "Tẩy điểm thành công. có thể lại điểm Tiềm Năng";
	elseif (2 == nType) then
		pPlayer.ResetFightSkillPoint();
		szMsg = "Tẩy điểm thành công. có thể cộng lại điểm Kỹ Năng";
	elseif (0 == nType) then
		pPlayer.ResetFightSkillPoint();
		pPlayer.SetTask(2,1,1);
		pPlayer.UnAssignPotential();
		szMsg = "Tẩy điểm thành công, có thể cộng lại điểm Tiềm Năng và Kỹ Năng.";
	end
	Setting:SetGlobalObj(pPlayer);
	Dialog:Say(szMsg);
	Setting:RestoreGlobalObj();
end

function tbAdminCard:OnChangeGenreFaction(pPlayer)
	local tbOpt	= {};
	local nFactionGenre = Faction:GetChangeGenreIndex(pPlayer);
	for nFactionId, tbFaction in ipairs(Player.tbFactions) do
		if (Faction:CheckGenreFaction(pPlayer, nFactionGenre, nFactionId) == 1) then
			table.insert(tbOpt, {tbFaction.szName, self.OnChangeGenreFactionSelected, self, pPlayer, nFactionId});
		end
	end
	table.insert(tbOpt,{"Kết thúc đối thoại"});
	
	local szMsg = "Hãy chọn lại môn phái mà bạn muốn gia nhập vào.";
	
	Setting:SetGlobalObj(pPlayer);
	Dialog:Say(szMsg, tbOpt);
	Setting:RestoreGlobalObj();
end

function tbAdminCard:OnChangeGenreFactionSelected(pPlayer, nFactionId)
	
	local nGenreId		 = Faction:GetChangeGenreIndex(pPlayer);
	local nPrevFaction   = Faction:Genre2Faction(pPlayer, nGenreId);
	local nResult, szMsg = Faction:ChangeGenreFaction(pPlayer, nGenreId, nFactionId);
	if(nResult == 1)then
		if (nPrevFaction == 0) then -- ֚һՎנў
			szMsg = "Bạn đã chọn %s Hãy tìm gặp thương nhân tẩy tủy để mua loại vũ khí của môn phái bạn vừa chọn dùng. Hãy chú ý lựa chọn đúng loại vũ khí của môn phái đó nhé.";
		else
			szMsg = "Bạn đã chuyển sang %s，Chú ý khi thay đổi phái thì Hệ trên phi phong và Hệ của ngũ hành ấn cũng thay đổi theo."
		end
		szMsg = string.format(szMsg, Player.tbFactions[nFactionId].szName);
	end
	
	Setting:SetGlobalObj(pPlayer);
	Dialog:Say(szMsg);
	Setting:RestoreGlobalObj();
end

