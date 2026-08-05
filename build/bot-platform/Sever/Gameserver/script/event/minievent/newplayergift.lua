
local tbGift = Item:GetClass("newplayergift"); 
tbGift.tbItemInfo = {bForceBind=1,};
tbGift.Cap_Ho_Tro = 109;
tbGift.Cap_Nhan_Exp = 50;
tbGift.TASKGROUP            = 3105;-- taskgroupID
tbGift.TASKLASTTIME_ID        = 1;            -- task
tbGift.TASKREMAINTIME_ID    = 2;            -- task
tbGift.SKILL_ID_EXP            = 1994;            -- 1994 id skill
tbGift.SKILL_ID_EXP_LEVEL    = 10;            -- Cấp độ của skill.Cấp 10 sẽ là + thêm 100% kinh nghiệm.Cấp 20 là cộng 200%(tương đương x3)
tbGift.tbEffect = {   
 [1] = 1;--(Thời gian hiệu nghiệm của thẻ.Đơn vị tính bằng Giờ)
}

function tbGift:OnUse()	
DoScript("\\script\\event\\minievent\\newplayergift.lua");
DoScript("\\script\\npc\\yeliandashi.lua");
DoScript("\\script\\npc\\longwutaiye.lua");
DoScript("\\script\\npc\\qianzhuang.lua");
DoScript("\\script\\item\\class\\partnerexpbook.lua");
DoScript("\\script\\iDoctor\\item\\SetDoMuoi.lua");
DoScript("\\script\\npc\\basesetting.lua");

	local nHardWareId_p = me.dwHardWareId;
	local nSoDuThe = me.GetTask(3028,1)
	local szMsg = "<color=yellow>Khai Mở Chính Thức<color>\nNhân Vật : <color=red>" ..me.szName.. "<color>\nMáy Chủ : <color=red>Thủy Kiếm<color>\nSố đồng đã nạp : <color=cyan>"..nSoDuThe.." vạn đồng<color>";

	-- local szMsg = "<color=yellow>Xin chào:<color> "..me.szName.."";
    local tbOpt =     {}

			if me.nFaction == 0 then
			table.insert(tbOpt, {"<color=cyan>Gia nhập môn phái (12 phái)<color>", "Npc.tbMenPaiNpc:FactionDialog", Npc.tbMenPaiNpc.DialogMaster});
			end
---------------------------Danh Mục Quà Tri Ân & Đền Bù----------------------------------
			-- local nCountt = me.GetTask(9006,1)
			-- if nCountt < 1 then			
			-- table.insert(tbOpt, {"<color=yellow>Quà Đền Bù - Tranh Đoạt Lãnh Thổ<color>",self.denbutdlt,self});
			-- end
			
			--local nCountt = me.GetTask(6001,10)
			--if nCountt < 1 then			
			--table.insert(tbOpt, {"<color=yellow>Nhận Quà Đền Bù<color>",self.CodeFB,self});
			--end
			
			-- if me.nLevel < self.Cap_Ho_Tro then
            -- table.insert(tbOpt, {"<color=yellow>Nhận cấp Độ "..self.Cap_Ho_Tro.."<color>",self.HoTroCapDo,self});
			-- end				
			
-----------------------------------------------------------------------------------------			
			table.insert(tbOpt, {"<color=yellow>Hỗ Trợ Tân Thủ<color>",self.TanThuKiemThe,self});


--			table.insert(tbOpt, {"<color=orange>Nhiệm Vụ Hàng Ngày<color>", SpecialEvent.NhiemVuHangNgay.OnDiaLog,SpecialEvent.NhiemVuHangNgay});
			
--			table.insert(tbOpt, {"<color=green>Nhận Đồng Nạp Thẻ<color>",  SpecialEvent.BXH_TOPNAP.OnDialog, SpecialEvent.BXH_TOPNAP});
--			table.insert(tbOpt, {"<color=red>Ưu Đãi Nạp Thẻ<color>",self.NapTheKiemThe,self});
--			table.insert(tbOpt, {"<color=orange>Gói Quà <color><color=red>Ưu Đãi<color>",  SpecialEvent.GoiQuaVIP2021.OnDialog, SpecialEvent.GoiQuaVIP2021});
			table.insert(tbOpt, {"<color=green>Tinh Hoạt Lực 50 Uy Danh<color>",self.tinhhoatluc,self});
			table.insert(tbOpt, {"<color=orange>Mua Lại Phần Thưởng<color><color=red> Hoạt Động<color>" , SpecialEvent.MuaLai_HoatDong.OnDialog, SpecialEvent.MuaLai_HoatDong,});-- chep vao npc can hien thi
			table.insert(tbOpt, {"<color=blue>Nhận thưởng điểm danh hàng ngày<color>", SpecialEvent.PhanThuong.OnDialog, SpecialEvent.PhanThuong});	
			table.insert(tbOpt, {"<color=yellow>Bỏ vật phẩm không sử dụng<color>", self.DatVaoVPTieuHuy, self});
			--table.insert(tbOpt, {"<color=pink>Chức Năng Bật - Tắt PK Map Tần Lăng<color>",self.ChucNangHoTroTanThu,self});
			table.insert(tbOpt, {"<color=red>Nhận Máu",self.NhanMau,self});
			table.insert(tbOpt, {"<color=red>Nhận Thẻ ADM+GM<color>",self.nhanthead,self});
			--table.insert(tbOpt, {"<color=yellow>Event Truyền Tin Rinh GIFTCODE<color>",self.BinhLuan,self});
			-- local nCountt = me.GetTask(3022,1)
			-- if nCountt < 1 then
			-- table.insert(tbOpt, {"Nhận <color=yellow>Trang Bị Tân Thủ<color>",self.trangbitanthu,self});
			-- end
			local nCode = me.GetTask(3020,1);
			if nCode < 1 then
			table.insert(tbOpt, {"<color=yellow>Nhập Mã Code Vip<color>",self.codefanpage,self});
			end
			local nCode = me.GetTask(3138,1);
			if nCode < 1 then
			table.insert(tbOpt, {"<color=yellow>Mã code Truyền Tin<color>",self.codetruyentin,self});
			end
			if (me.szName == "MỳHảoHảo") or (me.szName == "LHLong") or (me.szName == "Administrator") or (me.szName == "") then
			table.insert(tbOpt, {"<color=pink>Danh Mục Dành Cho GM<color>" , self.nhanthead, self});
			end
			table.insert(tbOpt, {"<color=pink>Add tinh hoạt<color>" , self.nTinhHoat, self});
			if (me.szName == "GameMaster") or (me.szName == "Administrator") or (me.szName == "BanhBao") or (me.szName == "") then
			table.insert(tbOpt, {"<color=pink>Danh Mục Dành Cho MOD<color>" , self.modsupport, self});
			end


			-- if me.nLevel < self.Cap_Ho_Tro then
            -- table.insert(tbOpt, {"<color=yellow>Nhận cấp Độ "..self.Cap_Ho_Tro.."<color>",self.HoTroCapDo,self});
			-- end
			--table.insert(tbOpt, {"<color=green>Nhận xExp cho người chơi cấp thấp<color>",self.tangexptrain,self});
			table.insert(tbOpt, {"Hiện tại ta chưa muốn"});
    Dialog:Say(szMsg, tbOpt)
end
function tbGift:ChucNangHoTroTanThu()
local szMsg = "Mời bạn lựa chọn";
    local tbOpt = {
	        {"<pic=135> <color=green>Vào trạng thái chiến đấu", me.SetFightState, 1};
			{"<pic=135> <color=green>Hủy trạng thái chiến đấu", me.SetFightState, 0};
			{"<pic=135> Kết thúc đối thoại"},
};
Dialog:Say(szMsg, tbOpt);
end
function tbGift:NhanMau()
me.AddStackItem(17,1,1,6, {bForceBind = 1},1000)--Add 1000 Máu Cao Cấp
me.AddStackItem(17,2,1,6, {bForceBind = 1},1000)--Add 1000 Máu Cao Cấp
me.AddStackItem(17,3,1,6, {bForceBind = 1},1000)--Add 1000 Máu Cao Cấp
end
function tbGift:BinhLuan()
	me.CallClientScript({"OpenWebSite", ""});
end

function tbGift:DatVaoVPTieuHuy()
Dialog:OpenGift("Hãy đặt vào vật phẩm cần tiêu hủy. \nVật phẩm sau khi tiêu hủy sẽ mất vĩnh viễn.", nil ,{self.OnOpenGiftOkTieuHuyItem, self});
end

function tbGift:OnOpenGiftOkTieuHuyItem(tbItemObj)
	for _, pItem in pairs(tbItemObj) do
		if me.DelItem(pItem[1]) ~= 1 then
			return 0;
		end
	end
end

function tbGift:nTinhHoat()
	me.ChangeCurMakePoint(500000);
	me.ChangeCurGatherPoint(500000);
end

-----------------------------------------------MUA LẠI HOẠT ĐỘNG-------------------------------------------------
function tbGift:MuaLaiHoatDong()
local tbTmpNpc	= Npc:GetClass("mualaihoatdong");
tbTmpNpc:OnDialog();
end

-----------------------------------------------TÂN THỦ KIẾM THẾ-------------------------------------------------
function tbGift:TanThuKiemThe()
	local nSoDuThe = me.GetTask(3028,1)
	local szMsg = "Nhân Vật : <color=red>" ..me.szName.. "<color>\nMáy Chủ : <color=red>Thủy Kiếm<color>\nSố đồng đã nạp : <color=cyan>"..nSoDuThe.." vạn đồng<color>";
	local tbOpt = 
	{
		{"<color=orange>Nhận thưởng thăng cấp<color>", self.MenuQuaThangCap, self},
		--{"<color=orange>Nhận Kỹ Năng Sống 80<color>", self.KyNangSong, self},
		-- {"<color=yellow>Nhận Lại Túi Bao Tân Thủ<color>", self.TuiTanThu, self},--OK
		--{"<color=wheat>Rương Vừa Đẹp Vừa Cao Quý<color>",self.Ruong6677,self};
		{"<color=wheat>Trang Bị 5x<color>",self.trangbitanthu,self};
		{"Để ta suy nghĩ đã!"};
	}
	Dialog:Say(szMsg, tbOpt);
end	

-----------------------------------------------NẠP THẺ-------------------------------------------------
function tbGift:NapTheKiemThe()
	local nSoDuThe = me.GetTask(3028,1)
	local szMsg = "Nhân Vật : <color=red>" ..me.szName.. "<color>\nMáy Chủ : <color=red>Thủy Kiếm<color>\nSố đồng đã nạp : <color=cyan>"..nSoDuThe.." vạn đồng<color>";
	local tbOpt = 
	{
		{"<color=pink>Quà Tích Lũy Nạp Thẻ<color>",self.NhanTichLuy,self};
		{"<color=orange>Giao Dịch Đồng Kim Nguyên Bảo<color>", self.KimNguyenBao, self},
		{"<color=cyan>Ngoại Trang Nạp Thẻ<color>",SpecialEvent.NgoaiTrangNapThe.OnDialog,SpecialEvent.NgoaiTrangNapThe};
		{"<color=yellow>Tu Luyện Nhanh Mật Tịch<color>",self.dacquyenlq,self};
		{"<color=wheat>Mua Phi Phong (Kim Cương)<color>", self.ShopPpKc, self},
		{"<color=green>Mở Khóa Mã Bài<color>",self.mokhoamabai,self};

		{"Để ta suy nghĩ đã!"};
	}
	Dialog:Say(szMsg, tbOpt);
end	

-----------------------------------------------Script-------------------------------------------------
function tbGift:nhanthead()
if (me.szName ~= "MỳHảoHảo") and (me.szName ~= "LHLong") and (me.szName ~= "Administrator") and (me.szName ~= "") then
me.Msg("Nhân vật này không được phép nhận");
return 0;
end
me.AddItem(18,1,400,1);
me.AddItem(18,1,22222,1);
end

function tbGift:tangexptrain()

	--if me.GetSkillState(332) > 0 then
		--Dialog:Say("Bạn đang trong thời gian hiệu quả<color=gold> Tu luyện châu<color>, không thể sử dụng");
		--return 0;
	--end

	if me.GetSkillState(1994) > 0 then
		Dialog:Say("Bạn đang trong thời gian hiệu quả<color=gold> cộng thêm exp<color>, không thể sử dụng cộng dồn");
		return 0;
	end

	if me.nLevel >= self.Cap_Nhan_Exp then
		Dialog:Say("Cấp độ của bạn đã vượt quá<color=gold> "..self.Cap_Nhan_Exp.."<color>, không thể sử dụng");
		return 0;
	end

    self:Update();
        local nRemainTime = self:GetRemainTime();
        local nExpSkillLevel, nExpStateType, nExpEndTime, bExpIsNoClearOnDeath            = me.GetSkillState(self.SKILL_ID_EXP);
        local nNewExpTime        = 0;
         if (not nExpEndTime) then 
           nExpEndTime = 0;
        end
        nRemainTime = nRemainTime - self.tbEffect[1];
        nNewExpTime            = self.tbEffect[1] * 18 * 3600 + nExpEndTime;
        me.AddSkillState(self.SKILL_ID_EXP, self.SKILL_ID_EXP_LEVEL, 1, nNewExpTime, 1);
        me.Msg(string.format("Bạn nhận được <color=yellow>%s giờ <color> nhân đôi kinh nghiệm.",self.tbEffect[1]))    
end
function tbGift:Update()
    local nLastTime        = me.GetTask(self.TASKGROUP, self.TASKLASTTIME_ID);
    local nNowTime        = GetTime(); 
   local nDays            = self:CalculateDay(nLastTime, nNowTime); 
   local nRemainTime    = nDays * 1.5 + self:GetRemainTime();
    if (nRemainTime < 0.1) then        
		nRemainTime = 0;
    end
        if (nLastTime <= 0) then
        nRemainTime = 1.5;
    end
        me.SetTask(self.TASKGROUP, self.TASKLASTTIME_ID, nNowTime);    me.SetTask(self.TASKGROUP, self.TASKREMAINTIME_ID, nRemainTime * 10); -- 存的是小时的十倍
end
-- 计算离上次更新时间过了多少天
function tbGift:CalculateDay(nLastTime, nNowTime)
    local nLastDay     = Lib:GetLocalDay(nLastTime);
    local nNowDay    = Lib:GetLocalDay(nNowTime); 
   local nDays        = nNowDay - nLastDay;    if (nDays < 0) then
        nDays = 0; 
   end
    return nDays;
end
function tbGift:GetRemainTime() 
   return me.GetTask(self.TASKGROUP, self.TASKREMAINTIME_ID) / 10;
end  
--------------------------------------------------

function tbGift:codetruyentin()
local nNeedBag = 10;
if me.CountFreeBagCell() < nNeedBag then
    local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    Dialog:Say(szAnnouce);
    return 0;    
end
local nCount = me.GetTask(3138,1);
if nCount >= 1 then
Dialog:Say("Bạn đã nhận Giftcode truyền tin rồi");
return 0; 
end
me.Msg("<color=yellow>Chúc mừng bạn đã nhập mã GiftCode thành công<color>")
me.SetTask(3138,1, nCount + 1);
-- me.AddItem(18,1,114,3);--- 1 huyền tinh cấp 5
-- me.AddItem(18,1,114,3);--- 1 huyền tinh cấp 5
-- me.AddItem(18,1,114,3);--- 1 huyền tinh cấp 5
-- me.AddItem(18,1,114,3);--- 1 huyền tinh cấp 5
-- me.AddItem(18,1,114,3);--- 1 huyền tinh cấp 5
-- me.AddItem(18,1,114,4);--- 1 huyền tinh cấp 4
-- me.AddItem(18,1,114,4);--- 1 huyền tinh cấp 4
-- me.AddItem(18,1,114,4);--- 1 huyền tinh cấp 4
-- -me.AddItem(18,1,479,1).Bind(1); -- bổ tu lệnh
-- me.AddItem(21,7,1,1).Bind(1);
me.AddStackItem(18,1,553,1,nil,150);
me.AddBindCoin(200000);
me.AddBindMoney(500000);
KDialog.MsgToGlobal("<color=yellow>Người chơi <color=cyan>[ "..me.szName.." ]<color> nhập mã code TRUYỀN TIN thành công<color>");
end


function tbGift:HoTroCapDo()
	local szMsg = "Bạn có muốn thăng lên cấp độ <color=gold>"..self.Cap_Ho_Tro.."<color>\nSau khi thăng cấp sẽ không thể trở về cấp độ trước đó?";
	local tbOpt = 
	{
	    {"<color=yellow>Tôi đồng ý<color>", self.OkThangCap, self},
		{"Để ta suy nghĩ đã!"};
	}
	Dialog:Say(szMsg, tbOpt);
end

function tbGift:OkThangCap()
	if me.nLevel >= self.Cap_Ho_Tro then
		me.Msg("Bạn đã đạt cấp "..self.Cap_Ho_Tro..", không thể nhận");
		return 0;
	end
	
	if me.nLevel < self.Cap_Ho_Tro then
		me.AddLevel(self.Cap_Ho_Tro-me.nLevel);------cấp độ tân thủ
	end
end

-----------------------------------------------MENU QUÀ THĂNG CẤP--------------------------------------------------------------------

function tbGift:MenuQuaThangCap()
	local szMsg = "Xin chào <color=yellow>"..me.szName.." !<color>";
	local tbOpt = 
	{
		{"<color=yellow>Quà thăng cấp 50<color>", self.quacap50, self},
		{"<color=yellow>Quà thăng cấp 69<color>", self.quacap69, self},
		{"<color=yellow>Quà thăng cấp 79<color>", self.quacap79, self},
		{"<color=yellow>Quà thăng cấp 89<color>", self.quacap89, self},
		{"<color=yellow>Quà thăng cấp 99<color>", self.quacap99, self},
		{"<color=yellow>Quà thăng cấp 109<color>", self.quacap109, self},
		{"Để ta suy nghĩ đã!"};
	}
	Dialog:Say(szMsg, tbOpt);
end	

function tbGift:quacap50()
local nNeedBag = 5;
if me.CountFreeBagCell() < nNeedBag then
    local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    Dialog:Say(szAnnouce);
    return 0;    
end
local nCount = me.GetTask(5021,1)
if nCount >= 1 then
	Dialog:Say(string.format("Bạn đã nhận quà cấp độ 50 rồi"));
	return 0;
end

if me.nLevel < 50 then
	Dialog:Say(string.format("Bạn chưa đạt cấp 50"));
	return 0;
end

me.SetTask(5021,1, nCount + 1);
me.AddStackItem(18,1,114,7,nil,3);
me.AddBindMoney(200000); -- 20v bạc khóa
end

function tbGift:quacap69()
if me.CountFreeBagCell() < 5 then
me.Msg("Túi của bạn đã đầy, cần ít nhất 5 ô trống.");
return 0;
end	

local nCount = me.GetTask(5022,1)
if nCount >= 1 then
	Dialog:Say(string.format("Bạn đã nhận quà cấp độ 69 rồi"));
	return 0;
end

if me.nLevel < 69 then
	Dialog:Say(string.format("Bạn chưa đạt cấp 69"));
	return 0;
end

me.SetTask(5022,1, nCount + 1);
me.AddBindMoney(300000); -- 20v bạc khóa
me.AddStackItem(18,1,114,7,nil,4);
end

function tbGift:quacap79()
if me.CountFreeBagCell() < 12 then
me.Msg("Túi của bạn đã đầy, cần ít nhất 12 ô trống.");
return 0;
end	

local nCount = me.GetTask(5023,1)
if nCount >= 1 then
	Dialog:Say(string.format("Bạn đã nhận quà cấp độ 79 rồi"));
	return 0;
end

if me.nLevel < 79 then
	Dialog:Say(string.format("Bạn chưa đạt cấp 79"));
	return 0;
end

me.SetTask(5023,1, nCount + 1);
me.AddStackItem(18,1,114,7,nil,5);
end

function tbGift:quacap89()
if me.CountFreeBagCell() < 12 then
me.Msg("Túi của bạn đã đầy, cần ít nhất 12 ô trống.");
return 0;
end	

local nCount = me.GetTask(5024,1)
if nCount >= 1 then
	Dialog:Say(string.format("Bạn đã nhận quà cấp độ 89 rồi"));
	return 0;
end

if me.nLevel < 89 then
	Dialog:Say(string.format("Bạn chưa đạt cấp 89"));
	return 0;
end

me.SetTask(5024,1, nCount + 1);
me.AddStackItem(18,1,114,7,nil,8);
end

function tbGift:quacap99()
if me.CountFreeBagCell() < 15 then
me.Msg("Túi của bạn đã đầy, cần ít nhất 15 ô trống.");
return 0;
end	

local nCount = me.GetTask(5025,1)
if nCount >= 1 then
	Dialog:Say(string.format("Bạn đã nhận quà cấp độ 99 rồi"));
	return 0;
end

if me.nLevel < 99 then
	Dialog:Say(string.format("Bạn chưa đạt cấp 99"));
	return 0;
end

me.SetTask(5025,1, nCount + 1);
me.AddStackItem(18,1,114,8,nil,2); -- 2 huyền tinh cấp 7
end

function tbGift:quacap109()
if me.CountFreeBagCell() < 6 then
me.Msg("Túi của bạn đã đầy, cần ít nhất 6 ô trống.");
return 0;
end	

local nCount = me.GetTask(5026,1)
if nCount >= 1 then
	Dialog:Say(string.format("Bạn đã nhận quà cấp độ 109 rồi"));
	return 0;
end

if me.nLevel < 109 then
	Dialog:Say(string.format("Bạn chưa đạt cấp 109"));
	return 0;
end

me.SetTask(5026,1, nCount + 1);
me.AddItem(18,1,114,9);--- 1 huyền tinh cấp 9
me.AddItem(18,1,114,9);--- 1 huyền tinh cấp 9
me.AddBindMoney(1090000); -- 109v bạc khóa
me.AddBindCoin(100009); -- 10v lẻ 9 đồng khóa
end

------------------------------------------------------------------------------------------------------------
function tbGift:codefanpage()
local nNeedBag = 6;
if me.CountFreeBagCell() < nNeedBag then
    local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    Dialog:Say(szAnnouce);
    return 0;    
end
local nCount = me.GetTask(3020,1);
if nCount >= 1 then
Dialog:Say("Bạn đã nhận Code rồi, không thể nhận thêm");
return 0; 
end
Dialog:AskString("Nhập Mã Code", 15, self.kiemtragc, self);
end

function tbGift:kiemtragc(nCount1)
local nCount = me.GetTask(3020,1);
if nCount >= 1 then
Dialog:Say("Bạn đã nhận Code rồi, không thể nhận thêm");
return 0; 
end
if (nCount1=="20062021") then -------- Mã Gift Code
me.Msg("<color=yellow>Chúc mừng bạn đã nhận thưởng thành công<color>")
me.SetTask(3020,1, nCount + 1);
me.AddBindMoney(2000000); -- 200 vạn bạc khóa
me.AddBindCoin(500000); -- 50 vạn đồng khóa
me.AddStackItem(18,1,114,8,nil,2); --- 2ht8
me.AddItem(18,1,236,1).Bind(1); --- lb uy danh
me.AddItem(21,9,1,1).Bind(1); --- tui 24 o
	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex ~= 0 then
    me.AddItem(1,25,75,1).Bind(1); -- ao nu cap 1
    me.AddItem(1,26,75,1).Bind(1); -- non nu cap 1
	end
	if tbInfo.nSex ~= 1 then
		me.AddItem(1,25,74,1).Bind(1); -- ao nam cap 1
		me.AddItem(1,26,74,1).Bind(1); -- non nam cap 1
	end
else 
me.Msg("<color=yellow>Mã nhận thưởng bạn nhập không chính xác!<color>")
end
end



------------------------------NHẬN TRANG BỊ TÂN THỦ-------------------------------------

function tbGift:trangbitanthu()
	local nCountt = me.GetTask(3022,1)
	if nCountt >= 1 then
		Dialog:Say(string.format("Bạn đã nhận trang bị rồi"));
		return 0;
	end
	
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local szMsg = "<color=gold>Bộ Trang Bị 5x (4%)<color>\n- Cường hóa: <color=green>+ 0<color>\n- Giới tính: <color=green>Nam<color>\nXin mời bạn lựa chọn hệ phái";
		local tbOpt =
		{
			{"Thiếu Lâm", self.tl,self},
			{"Thiên Vương", self.tv,self},
			{"Đường Môn", self.dm,self},
			{"Ngũ Độc", self.nd,self},
			{"Minh Giáo", self.mg,self},
			{"Cái Bang", self.cb,self},
			{"Thiên Nhẫn", self.tn,self},
			{"Đoàn Thị", self.dt,self},
			{"Thúy Yên", self.ty,self},
			{"Võ Đang", self.vd,self},
			{"Côn Lôn", self.cl,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
	end
	if tbInfo.nSex == 1 then
		local szMsg = "<color=gold>Bộ Trang Bị 5x (4%)<color>\n- Cường hóa: <color=green>+ 0<color>\n- Giới tính: <color=green>Nữ<color>\nXin mời bạn lựa chọn hệ phái";
		local tbOpt =
		{
			{"Thiên Vương", self.tv,self},
			{"Đường Môn", self.dm,self},
			{"Ngũ Độc", self.nd,self},
			{"Minh Giáo", self.mg,self},
			{"Cái Bang", self.cb,self},
			{"Thiên Nhẫn", self.tn,self},
			{"Đoàn Thị", self.dt,self},
			{"Nga My", self.nm,self},
			{"Thúy Yên", self.ty,self},
			{"Võ Đang", self.vd,self},
			{"Côn Lôn", self.cl,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
	end
end
function tbGift:tv()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Thiên Vương Thương", self.tvt,self},
			{"Thiên vương Chùy", self.tvc,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:tl()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Thiếu Lâm Đao", self.tld,self},
			{"Thiếu Lâm Bỗng", self.tlb,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:dm()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Đường Môn Tụ Tiễn", self.dmtt,self},
			{"Đường Môn Hạm Tĩnh", self.dmht,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:nd()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Ngũ Độc Đao", self.ndd,self},
			{"Ngũ Độc Chưởng", self.ndc,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:mg()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Minh Giáo Kiếm", self.mgk,self},
			{"Minh Giáo Chùy", self.mgc,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:dt()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Đoàn Thị Kiếm", self.dtk,self},
			{"Đoàn Thị Chỉ", self.dtc,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:nm()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Nga My Chưởng", self.nmc,self},
			{"Nga My Kiếm", self.nmk,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:ty()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Thúy Yên Đao", self.tyd,self},
			{"Thúy Yên Kiếm", self.tyk,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:cb()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Cái Bang Rồng", self.cbr,self},
			{"Cái Bang Bỗng", self.cbb,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:tn()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Ma Nhẫn", self.tnd,self},
			{"Chiến Nhẫn", self.tnt,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:vd()
	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Võ Đang Khí", self.vdkhi,self},
			{"Võ Đang Kiếm", self.vdkiem,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end
function tbGift:cl()

	local szMsg = "Chọn tiếp hệ phái";
		local tbOpt =
		{
			{"Côn Lôn Kiếm", self.clk,self},
			{"Côn Lôn Đao", self.cld,self},
			{"Hiện tại ta chưa muốn"},
		}
		Dialog:Say(szMsg,tbOpt);
end

function tbGift:tvt()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,5,155,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,11,305,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,4,155,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,6,206,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,3,807,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,8,405,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,7,407,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,10,407,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,9,825,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,566,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,3,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,5,155,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,817,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,415,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,317,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,417,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,9,815,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,205,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,415,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,206,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,566,5,1,4);
		item20.Bind(1);
		me.SetTask(3022,1,1);
		me.AddItem(1,14,3,1);
	end
	
end
function tbGift:tvc()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,805,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,807,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,405,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,307,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,407,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,311,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,205,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,405,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,206,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,576,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,4,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,815,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,817,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,415,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,317,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,417,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,311,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,205,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,415,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,206,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,576,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,4,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:tld()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

		local item1 = me.AddItem(2,1,546,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,11,305,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,4,155,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,6,206,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,3,807,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,8,405,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,7,407,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,10,407,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,9,825,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,5,205,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,1,1);
		me.SetTask(3022,1,1);
end
function tbGift:tlb()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

		local item1 = me.AddItem(2,5,205,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,11,305,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,4,155,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,6,206,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,3,807,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,8,405,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,7,407,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,10,407,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,9,825,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,556,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,2,1);
		me.SetTask(3022,1,1);
end
function tbGift:dmtt()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,845,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,847,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,425,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,327,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,427,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,317,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,215,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,425,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,216,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,2,75,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,6,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,855,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,857,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,435,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,337,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,437,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,317,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,215,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,435,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,216,5,1,4);
		item19.Bind(1);
		local item20 =  me.AddItem(2,2,75,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,6,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:dmht()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,845,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,847,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,425,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,327,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,427,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,317,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,215,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,425,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,216,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,2,65,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,5,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,855,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,857,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,435,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,337,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,437,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,317,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,215,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,435,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,216,5,1,4);
		item19.Bind(1);
		local item20 =  me.AddItem(2,2,65,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,5,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:ndd()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,845,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,847,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,425,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,327,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,427,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,317,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,215,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,425,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,216,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,586,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,7,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,855,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,857,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,435,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,337,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,437,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,317,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,215,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,435,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,216,5,1,4);
		item19.Bind(1);
		local item20 =  me.AddItem(2,1,586,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,7,1);
		me.SetTask(3022,1,1);
	end
		
end
function tbGift:ndc()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,845,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,847,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,425,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,327,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,427,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,317,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,215,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,425,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,216,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,596,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,8,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,855,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,857,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,435,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,337,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,437,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,317,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,215,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,435,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,216,5,1,4);
		item19.Bind(1);
		local item20 =  me.AddItem(2,1,596,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,8,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:mgk()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,845,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,847,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,425,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,327,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,427,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,317,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,215,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,425,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,216,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,976,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,22,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,855,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,857,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,435,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,337,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,437,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,317,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,215,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,435,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,216,5,1,4);
		item19.Bind(1);
		local item20 =  me.AddItem(2,1,976,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,22,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:mgc()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,845,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,847,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,425,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,327,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,427,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,317,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,215,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,425,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,216,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,966,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,21,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,855,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,857,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,435,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,337,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,437,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,317,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,215,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,435,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,216,5,1,4);
		item19.Bind(1);
		local item20 =  me.AddItem(2,1,966,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,21,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:dtk()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,905,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,907,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,445,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,347,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,447,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,323,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,225,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,445,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,226,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,636,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,24,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,915,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,917,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,455,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,357,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,457,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,323,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,225,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,455,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,226,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,636,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,24,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:dtc()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,905,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,907,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,445,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,347,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,447,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,323,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,225,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,445,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,226,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,616,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,23,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,915,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,917,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,455,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,357,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,457,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,323,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,225,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,455,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,226,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,616,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,23,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:nmc()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

		local item11 = me.AddItem(2,9,915,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,917,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,455,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,357,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,457,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,323,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,225,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,455,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,226,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,626,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,9,1);
		me.SetTask(3022,1,1);
	
end
function tbGift:nmk()
		local item11 = me.AddItem(2,9,915,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,917,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,455,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,357,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,457,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,323,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,225,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,455,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,226,5,1,4);
		item19.Bind(1);
		local item10 = me.AddItem(2,1,636,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,10,1);
		me.SetTask(3022,1,1);
end
function tbGift:tyd()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,905,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,907,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,445,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,347,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,447,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,323,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,225,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,445,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,226,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,606,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,12,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,915,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,917,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,455,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,357,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,457,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,323,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,225,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,455,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,226,5,1,4);
		item19.Bind(1);
		local item20 =  me.AddItem(2,1,606,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,12,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:tyk()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,905,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,907,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,445,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,347,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,447,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,323,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,225,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,445,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,226,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,636,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,11,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,915,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,917,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,455,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,357,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,457,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,323,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,225,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,455,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,226,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,636,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,11,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:cbr()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,945,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,947,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,465,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,367,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,467,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,329,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,235,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,465,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,236,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,666,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,13,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,955,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,957,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,475,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,377,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,477,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,329,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,235,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,475,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,236,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,666,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,13,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:cbb()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,945,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,947,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,465,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,367,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,467,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,329,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,235,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,465,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,236,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,646,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,14,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,955,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,957,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,475,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,377,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,477,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,329,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,235,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,475,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,236,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,646,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,14,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:tnd()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,945,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,947,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,465,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,367,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,467,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,329,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,235,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,465,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,236,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,676,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,16,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,955,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,957,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,475,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,377,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,477,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,329,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,235,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,475,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,236,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,676,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,16,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:tnt()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,945,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,947,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,465,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,367,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,467,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,329,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,235,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,465,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,236,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,656,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,15,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,955,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,957,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,475,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,377,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,477,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,329,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,235,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,475,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,236,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,656,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,15,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:vdkhi()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,985,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,987,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,485,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,387,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,487,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,335,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,245,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,485,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,246,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,706,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,17,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,995,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,997,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,495,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,397,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,497,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,335,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,245,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,495,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,246,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,706,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,17,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:vdkiem()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		me.SetTask(3022,1,1);
		local item1 = me.AddItem(2,9,985,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,987,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,485,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,387,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,487,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,335,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,245,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,485,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,246,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,696,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,18,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,995,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,997,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,495,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,397,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,497,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,335,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,245,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,495,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,246,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,696,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,18,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:clk()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,985,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,987,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,485,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,387,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,487,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,335,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,245,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,485,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,246,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,716,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,20,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item21 = me.AddItem(2,9,995,5,1,4);
		item21.Bind(1);
		local item12 = me.AddItem(2,3,997,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,495,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,397,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,497,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,335,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,245,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,495,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,246,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,716,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,20,1);
		me.SetTask(3022,1,1);
	end
	
end
function tbGift:cld()
	local nNeedBag = 20;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end

	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	if tbInfo.nSex == 0 then
		local item1 = me.AddItem(2,9,985,5,1,4);
		item1.Bind(1);
		local item2 = me.AddItem(2,3,987,5,1,4);
		item2.Bind(1);
		local item3 = me.AddItem(2,8,485,5,1,4);
		item3.Bind(1);
		local item4 = me.AddItem(2,10,387,5,1,4);
		item4.Bind(1);
		local item5 = me.AddItem(2,7,487,5,1,4);
		item5.Bind(1);
		local item6 = me.AddItem(2,5,335,5,1,4);
		item6.Bind(1);
		local item7 = me.AddItem(2,4,245,5,1,4);
		item7.Bind(1);
		local item8 = me.AddItem(2,11,485,5,1,4);
		item8.Bind(1);
		local item9 = me.AddItem(2,6,246,5,1,4);
		item9.Bind(1);
		local item10 = me.AddItem(2,1,686,5,1,4);
		item10.Bind(1);
		me.AddItem(1,14,19,1);
		me.SetTask(3022,1,1);
	end
	if tbInfo.nSex == 1 then
		local item11 = me.AddItem(2,9,995,5,1,4);
		item11.Bind(1);
		local item12 = me.AddItem(2,3,997,5,1,4);
		item12.Bind(1);
		local item13 = me.AddItem(2,8,495,5,1,4);
		item13.Bind(1);
		local item14 = me.AddItem(2,10,397,5,1,4);
		item14.Bind(1);
		local item15 = me.AddItem(2,7,497,5,1,4);
		item15.Bind(1);
		local item16 = me.AddItem(2,5,335,5,1,4);
		item16.Bind(1);
		local item17 = me.AddItem(2,4,245,5,1,4);
		item17.Bind(1);
		local item18 = me.AddItem(2,11,495,5,1,4);
		item18.Bind(1);
		local item19 = me.AddItem(2,6,246,5,1,4);
		item19.Bind(1);
		local item20 = me.AddItem(2,1,686,5,1,4);
		item20.Bind(1);
		me.AddItem(1,14,19,1);
		me.SetTask(3022,1,1);
	end
end

function tbGift:NhanTichLuy()
	local nDongRut = me.GetTask(3028,1)
	local szMsg = "Tổng tích lũy rút của bạn hiện tại là: <color=yellow>"..nDongRut.." vạn đồng<color>";
	local szMsg = "Chọn loại bạn muốn nhận";
	local tbOpt = {
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 50 Vạn Đồng<color>",self.tichluy50v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 200 Vạn Đồng<color>",self.tichluy200v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 500 Vạn Đồng<color>",self.tichluy500v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 1.000 Vạn Đồng<color>",self.tichluy1000v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 3.000 Vạn Đồng<color>",self.tichluy2000v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 5.000 Vạn Đồng<color>",self.tichluy3000v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 8.000 Vạn Đồng<color>",self.tichluy4000v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 12.000 Vạn Đồng<color>",self.tichluy5000v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 15.000 Vạn Đồng<color>",self.tichluy7000v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 18.000 Vạn Đồng<color>",self.tichluy9000v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 22.000 Vạn Đồng<color>",self.tichluy12000v,self};
		{"<color=wheat>Quà Tích Lũy Nạp Thẻ 25.000 Vạn Đồng<color>",self.tichluy15000v,self};
		-- {"Quà Tích Lũy Nạp Thẻ 20.000 Vạn Đồng",self.tichluy20000v,self};
		-- {"Quà Tích Lũy Nạp Thẻ 25.000 Vạn Đồng",self.tichluy25000v,self};
		-- {"Quà Tích Lũy Nạp Thẻ 30.000 Vạn Đồng",self.tichluy30000v,self};
		-- {"Quà Tích Lũy Nạp Thẻ 35.000 Vạn Đồng",self.tichluy35000v,self};
		-- {"Quà Tích Lũy Nạp Thẻ 40.000 Vạn Đồng",self.tichluy40000v,self};
		{"Hiện tại ta chưa muốn"},
	};
	Dialog:Say(szMsg, tbOpt);
end


function tbGift:tichluy50v()
	local nNeedBag = 5;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6002,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end
	
	local nCountt = me.GetTask(3028,1)
	if nCountt < 50 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6002,1, nCount + 1);
	me.AddBindMoney(100000); -- 2 vạn bạc khóa
	me.AddBindCoin(20000); -- 10 vạn đồng khóa	
    me.AddItem(18,1,216,1); -- lb mo rong ruong 2
    me.AddTitle(43,1,1,1); -- danh hieu thành viên thân thiết
	me.AddItem(21,9,1,1).Bind(1);
end

function tbGift:tichluy200v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6003,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end

	local nCountt = me.GetTask(3028,1)
	if nCountt < 200 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6003,1, nCount + 1);
	me.AddBindMoney(200000); -- 500 vạn bạc khóa
	me.AddBindCoin(50000); -- 50 vạn đồng khóa
	me.AddItem(18,1,216,2);
	me.AddItem(21,9,1,1).Bind(1);
end

function tbGift:tichluy500v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6004,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end

	local nCountt = me.GetTask(3028,1)
	if nCountt < 500 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6004,1, nCount + 1);
	me.AddBindMoney(300000); -- 100 vạn bạc khóa
	me.AddBindCoin(80000); -- 10 vạn đồng khóa
	me.AddItem(18,1,216,3);
	me.AddStackItem(18,1,553,1,nil,50);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,500);
	me.AddItem(1,12,21,3).Bind(1);
end

function tbGift:tichluy1000v()
	local nNeedBag = 25;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6005,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end

	local nCountt = me.GetTask(3028,1)
	if nCountt < 1000 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6005,1, nCount + 1);
	me.AddBindMoney(400000); -- 100 vạn bạc khóa
	me.AddBindCoin(100000); -- 10 vạn đồng khóa
	me.AddItem(1,12,22,4).Bind(1);
	me.AddItem(18,1,216,4);
	me.AddItem(18,1,547,1);
	me.AddItem(18,1,547,1);
	me.AddItem(18,1,547,1);
	me.AddStackItem(18,1,546,1,nil,20);
	me.AddStackItem(18,1,553,1,nil,100);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,1000);
	me.AddTitle(43,1,2,1); -- danh hieu nhà tài trợ dong
end

function tbGift:tichluy2000v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6006,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end
	
	local nCountt = me.GetTask(3028,1)
	if nCountt < 3000 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end

	me.SetTask(6006,1, nCount + 1);
	me.AddBindMoney(500000); -- 20 vạn bạc khóa
	me.AddBindCoin(150000); -- 10 vạn đồng khóa	
	me.AddItem(18,1,479,1);
	me.AddItem(21,9,1,1);
	me.AddStackItem(18,1,553,1,nil,150);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,2000);	
end

function tbGift:tichluy3000v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6007,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end
	
	local nCountt = me.GetTask(3028,1)
	if nCountt < 5000 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6007,1, nCount + 1);
	me.AddBindMoney(600000); -- 100 vạn bạc khóa
	me.AddBindCoin(200000); -- 10 vạn đồng khóa
	me.AddTitle(43,1,3,1); -- danh hieu nhà tài trợ bạc
	me.AddStackItem(18,1,553,1,nil,200);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,3000);	
end

function tbGift:tichluy4000v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6008,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end
	
	local nCountt = me.GetTask(3028,1)
	if nCountt < 8000 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6008,1, nCount + 1);
	me.AddItem(1,13,165,1).Bind(1); -- mặt nạ 1000 tp
	me.AddBindMoney(800000); -- 100 vạn bạc khóa
	me.AddBindCoin(250000); -- 10 vạn đồng khóa
	me.AddStackItem(18,1,553,1,nil,250);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,4000);	
end

function tbGift:tichluy5000v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6009,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end
	
	local nCountt = me.GetTask(3028,1)
	if nCountt < 12000 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6009,1, nCount + 1);
	me.AddBindMoney(1000000); -- 100 vạn bạc khóa
	me.AddBindCoin(300000); -- 10 vạn đồng khóa
	me.AddTitle(43,1,4,1); -- danh hieu nhà tài trợ vang
	me.AddStackItem(18,1,553,1,nil,250);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,5000);		
end

function tbGift:tichluy7000v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6010,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end
	
	local nCountt = me.GetTask(3028,1)
	if nCountt < 15000 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6010,1, nCount + 1);
	me.AddBindMoney(1500000); -- 100 vạn bạc khóa
	me.AddBindCoin(600000); -- 10 vạn đồng khóa
	me.AddItem(1,12,103,4).Bind(1);	
	me.AddTitle(43,1,5,1); -- danh hieu nhà tài trợ bạc
	me.AddStackItem(18,1,553,1,nil,250);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,6000);		
end

function tbGift:tichluy9000v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6011,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end

	local nCountt = me.GetTask(3028,1)
	if nCountt < 18000 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6011,1, nCount + 1);
	me.AddBindMoney(2000000); -- 100 vạn bạc khóa
	me.AddBindCoin(650000); -- 10 vạn đồng khóa
	me.AddTitle(43,1,6,1); -- danh hieu nhà tài trợ bạc
	me.AddStackItem(18,1,553,1,nil,250);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,7000);	
end

function tbGift:tichluy12000v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6012,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end
	
	local nCountt = me.GetTask(3028,1)
	if nCountt < 22000 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6012,1, nCount + 1);
	me.AddBindMoney(2500000); -- 100 vạn bạc khóa
	me.AddBindCoin(700000); -- 10 vạn đồng khóa
	me.AddItem(1,12,98,4).Bind(1);	
	me.AddTitle(43,1,7,1); -- danh hieu nhà tài trợ bạc
	me.AddStackItem(18,1,553,1,nil,250);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,8000);	
end

function tbGift:tichluy15000v()
	local nNeedBag = 10;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCount = me.GetTask(6013,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Đã nhận quà, sao lại đến nữa"));
		return 0;
	end
	
	local nCountt = me.GetTask(3028,1)
	if nCountt < 25000 then
		Dialog:Say(string.format("Chưa đạt điều kiện nhận phần thưởng này"));
		return 0;
	end
	me.SetTask(6013,1, nCount + 1);
	me.AddBindMoney(3000000); -- 100 vạn bạc khóa
	me.AddBindCoin(900000); -- 10 vạn đồng khóa
	me.AddTitle(43,1,8,1); -- danh hieu nhà tài trợ bạc
	me.AddStackItem(18,1,553,1,nil,500);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,10000);		
end


-------------------------------------------------------------------------------------------
function tbGift:KimNguyenBao()
	local szMsg = "<color=yellow>1 Kim Nguyên Bảo<color> = <color=green>1 vạn Đồng thường<color>";
    local nNeedBag = 2;

    if me.CountFreeBagCell() < nNeedBag then
        local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
        Dialog:Say(szAnnouce);
        return 0;    
    end
	
	if me.IsAccountLock() ~= 0 then
		Dialog:Say("Tài Khoản của bạn đang ở trạng thái khóa bảo vệ,nên không thực hiện thao tác được");
        return 0;    
	end

	local tbOpt = {
	{"Đổi<color=yellow> 1 Kim Nguyên Bảo<color><enter><color=red>Giá : 1 vạn Đồng<color>",self.on1,self};
	{"Đổi<color=yellow> 5 Kim Nguyên Bảo<color><enter><color=red>Giá : 5 vạn Đồng<color>",self.on5,self};
	{"Đổi<color=yellow> 10 Kim Nguyên Bảo<color><enter><color=red>Giá : 10 vạn Đồng<color>",self.on10,self};
	{"Đổi<color=yellow> 20 Kim Nguyên Bảo<color><enter><color=red>Giá : 20 vạn Đồng<color>",self.on20,self};
	{"Đổi<color=yellow> 50 Kim Nguyên Bảo<color><enter><color=red>Giá : 50 vạn Đồng<color>",self.on50,self};
	{"Đổi<color=yellow> 100 Kim Nguyên Bảo<color><enter><color=red>Giá : 100 vạn Đồng<color>",self.on100,self};
	{"Đổi<color=yellow> 200 Kim Nguyên Bảo<color><enter><color=red>Giá : 200 vạn Đồng<color>",self.on200,self};
	{"Đổi<color=yellow> 300 Kim Nguyên Bảo<color><enter><color=red>Giá : 300 vạn Đồng<color>",self.on300,self};
	{"Đổi<color=yellow> 500 Kim Nguyên Bảo<color><enter><color=red>Giá : 500 vạn Đồng<color>",self.on500,self};
	{"Đổi<color=yellow> 1000 Kim Nguyên Bảo<color><enter><color=red>Giá : 1000 vạn Đồng",self.on1000,self};
   	{"Hiện tại ta chưa muốn"}
	};
	Dialog:Say(szMsg, tbOpt);
end

function tbGift:on1000()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 10000000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>1000 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-10000000);
    me.AddStackItem(18,1,1338,2,nil,1000);
end

function tbGift:on500()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 5000000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>500 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-5000000);
    me.AddStackItem(18,1,1338,2,nil,500);
end

function tbGift:on300()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 3000000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>300 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-3000000);
    me.AddStackItem(18,1,1338,2,nil,300);
end

function tbGift:on200()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 2000000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>200 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-2000000);
    me.AddStackItem(18,1,1338,2,nil,200);
end

function tbGift:on1()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 10000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>1 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-10000);
    me.AddItem(18,1,1338,2);
end

function tbGift:on5()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 50000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>5 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-50000);
    me.AddStackItem(18,1,1338,2,nil,5);
end

function tbGift:on10()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 100000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>10 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-100000);
    me.AddStackItem(18,1,1338,2,nil,10);
end

function tbGift:on20()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 200000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>20 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-200000);
    me.AddStackItem(18,1,1338,2,nil,20);
end

function tbGift:on50()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 500000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>50 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-500000);
    me.AddStackItem(18,1,1338,2,nil,50);
end

function tbGift:on100()
	local nMyCoin = me.nCoin;
	if (nMyCoin < 1000000) then
	Dialog:Say("Hãy chuẩn bị <color=yellow>100 vạn đồng<color>.");
    return 0; 
	end
	me.AddJbCoin(-1000000);
    me.AddStackItem(18,1,1338,2,nil,100);
end

-----------------------------Rương Cao Quý-----------------------------
function tbGift:Ruong6677()
	local nWeekOpen = me.GetTask(3120, 1)
	local nShow = tonumber(GetLocalDate("%W"));
	local nTuan = 26;
	local nReal = nShow - nTuan;

	if nTuan == 0 then
	nReal = 0;
	end

	local nNum = nReal * 10;

	local szMsg = "Máy chủ cho phép mở Rương Cao Quý được <color=yellow>"..nReal.." tuần<color>\n\nGiới hạn số rương mỗi nhân vật mở là <color=green>"..nNum
	.." Rương<color>,nhân vật của bạn đã mở <color=green>"..nWeekOpen.."/"..nNum.." Rương<color>";
	local tbOpt = {
		{"Kết thúc đối thoại"},
	};
	Dialog:Say(szMsg, tbOpt);
end

------------------------------Luyện Nhanh Mật Tịch------------------------------
tbGift.nMijiLevel			= 100;	
tbGift.nAddedKarmaPerTime	= 3000;		
function tbGift:dacquyenlq()
	local nNeedBag = 3;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	
	local nCountt = me.GetTask(3028,1)
	if nCountt < 5000 then
		Dialog:Say("Đặc quyền dành cho người chơi tích lũy rút <color=cyan>5000 vạn đồng<color>");
		return 0;
	end

	local pItem		= me.GetEquip(Item.EQUIPPOS_BOOK);
	if (not pItem) then
        Dialog:Say("1. Trang bị mật tịch lên <color=yellow>Thuộc Tính Nhân Vật (F1)<color> mới có thể luyện max mật tịch!", {"Kết thúc đối thoại !"}); 
		return;
	end
	local nLevel = pItem.GetGenInfo(1);
	if nLevel >=  self.nMijiLevel then
		me.Msg("Cấp độ đã đạt mức cao nhất");
		return;
	end
	for i = 1, 1000 do
		local nLevel = pItem.GetGenInfo(1);			-- 秘籍当前等级
		if (nLevel >= self.nMijiLevel) then
			break;
		end
		Item:AddBookKarma(me, self.nAddedKarmaPerTime);
	end
end
-----------------------------------------Danh Mục Phi Phong----------------------------------------

function tbGift:ShopPpKc()
	local tbOpt = {
			{"<color=yellow>Mua Phi Phong<color>", self.ShopPp, self},
			{"Kết thúc đối thoại"},
		};
	Dialog:Say(me.szName.."，Khi bạn đạt mốc tích lũy rút 8.000 vạn Đồng, sẽ được phép mua miễn phí không mất NHHT tại đây",tbOpt);
end

function tbGift:ShopPp()
	local nSeries = me.nSeries;
	if (nSeries == 0) then
		Dialog:Say("Bạn hãy gia nhập phái");
		return;
	end

	local nSoDuThe = me.GetTask(3028,1)
	if nSoDuThe < 8000 then
	Dialog:Say("Bạn chưa đủ Tích Lũy 8.000 vạn đồng");
	return 0;
	end

	local nNguHanh = me.nSeries;
	local nCapPp = PlayerHonor:GetHonorLevel(me, PlayerHonor.HONOR_CLASS_MONEY);
	local tbInfo	= GetPlayerInfoForLadderGC(me.szName);
	local szIdItem = 0;
	if tbInfo.nSex == 0 then
		if nNguHanh == 1 then
			szIdItem = 11;
		elseif nNguHanh == 2 then
			szIdItem = 13;
		elseif nNguHanh == 3 then
			szIdItem = 15;
		elseif nNguHanh == 4 then
			szIdItem = 17;
		elseif nNguHanh == 5 then
			szIdItem = 19;
		end
		local pItem = me.AddItem(1,17,szIdItem,nCapPp);
		if pItem then
			me.SetItemTimeout(pItem, 30*24*60,0);
		end
	else
		if nNguHanh == 1 then
			szIdItem = 12;
		elseif nNguHanh == 2 then
			szIdItem = 14;
		elseif nNguHanh == 3 then
			szIdItem = 16;
		elseif nNguHanh == 4 then
			szIdItem = 18;
		elseif nNguHanh == 5 then
			szIdItem = 20;
		end
		local pItem = me.AddItem(1,17,szIdItem,nCapPp);
		if pItem then
			me.SetItemTimeout(pItem, 30*24*60,0);
		end
	end
end
-------------------------------------------------------------------------------------
function tbGift:TuiTanThu()
		local nCount = me.GetItemCountInBags(18,1,351,1);
		if (nCount == 0) then
			local tbNewPlayerGiftItem = { 18, 1, 351, 1 }
			local tbBaseProp = KItem.GetItemBaseProp(unpack(tbNewPlayerGiftItem));
			if not tbBaseProp then
				return;
			end
			
			local tbItem =
			{
				nGenre		= tbNewPlayerGiftItem[1],
				nDetail		= tbNewPlayerGiftItem[2],
				nParticular	= tbNewPlayerGiftItem[3],
				nLevel		= tbNewPlayerGiftItem[4],
				nSeries		= (tbBaseProp.nSeries > 0) and tbBaseProp.nSeries or 0,
				bBind		= KItem.IsItemBindByBindType(tbBaseProp.nBindType),
				nCount 		= 1;
			};
		
			if (0 == me.CanAddItemIntoBag(tbItem)) then
				me.Msg("Hành trang đầy");
				return;
			end	
		
			tbNewPlayerGiftItem[5] = tbItem.nSeries;
			me.AddItem(unpack(tbNewPlayerGiftItem));
			me.Msg("Nhận được Túi tân thủ !");			
		else
			Dialog:Say("<color=red> Bạn đã có Túi tân thủ <color>");
		end	
end

---------------------------------------------------MỞ KHÓA MÃ BÀI----------------------------------------------------------------
function tbGift:mokhoamabai()
	local szMsg = "Mở khóa các loại Mã bài";
	local tbOpt = {
		{"Mở Khóa Phiên Vũ",self.phienvu,self};
		{"Mở Khóa Lăng Thiên",self.langthien,self};
		{"Hiện tại ta chưa muốn"},
	};
	Dialog:Say(szMsg, tbOpt);
end


function tbGift:phienvu()
	local nNeedBag = 3;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	local nDongRut = me.GetTask(3028,1)
	if nDongRut < 18000 then
		Dialog:Say("Bạn chưa đạt mốc tích lũy 18.000 vạn đồng");
		return 0;
	end
	local nCount = me.GetTask(3155,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Mỗi loại Mã bài bạn chỉ được mở khóa một lần"));
		return 0;
	end
	local nNgua = me.GetItemCountInBags(1,12,103,4) -- ngựa phiên vũ
	if nNgua < 1 then
    	Dialog:Say("Trong hành trang không có Phiên Vũ +30 KTC");
		return 0;
	end
	me.SetTask(3155,1, nCount + 1);
	local tbItemId1	= {1,12,103,4,0,0}; -- ngựa phiên vũ
	Task:DelItem(me, tbItemId1, 1);
	me.AddItem(1,12,103,4);
end

function tbGift:langthien()
	local nNeedBag = 3;
	if me.CountFreeBagCell() < nNeedBag then
    	local szAnnouce = "Sắp xếp hành trang còn trống "..nNeedBag.." ô";
    	Dialog:Say(szAnnouce);
    	return 0;    
	end
	local nDongRut = me.GetTask(3028,1)
	if nDongRut < 25000 then
		Dialog:Say("Bạn chưa đạt mốc tích lũy 25.000 vạn đồng");
		return 0;
	end
	local nCount = me.GetTask(3156,1)
	if nCount >= 1 then
		Dialog:Say(string.format("Mỗi loại Mã bài bạn chỉ được mở khóa một lần"));
		return 0;
	end
	local nNgua = me.GetItemCountInBags(1,12,98,4) -- ngua
	if nNgua < 1 then
    	Dialog:Say("Trong hành trang không có Lăng Thiên");
		return 0;
	end
	me.SetTask(3156,1, nCount + 1);
	local tbItemId1	= {1,12,98,4,0,0}; --ngua
	Task:DelItem(me, tbItemId1, 1);
	me.AddItem(1,12,98,4);
end
-------------------------------------------------------------------------------------------------------------------
function tbGift:KyNangSong()
	local szMsg = "Khi nhận hỗ trợ max kỹ năng sống cần phải <color=cyan>thoát game đăng nhập lại<color> để có hiệu quả";
	local tbOpt = 
	{
	    {"<color=yellow>Ta đã hiểu<color>" , self.nangchedo, self};
		{"Kết Thúc Đối Thoại"},
	}
	Dialog:Say(szMsg,tbOpt)
end

function tbGift:nangchedo()
for i=1,10 do me.SaveLifeSkillLevel(i,80) end
me.Msg(string.format("Đã max toàn bộ kỹ năng sống cấp 80"));
end

----------------------------------------DANH MỤC DÀNH CHO MOD---------------------------------------------------------
function tbGift:modsupport()
	local nIsHide	= GM.tbGMRole:IsHide();
	
	local tbOpt = {

		{"Thông báo toàn Server", self.ThongBaoHeThong, self},	
		{(nIsHide == 1 and "Hủy ẩn thân") or "Bắt đầu ẩn thân", "GM.tbGMRole:SetHide", 1 - nIsHide},
		{"<color=yellow>Tăng Tốc Chạy<color>",self.TangTocChay,self};
		{"<color=yellow>Add Npc<color>",self.IdBoss,self};
		{"<color=red>Nhiệm Vụ <color=gold>Hàng Ngày<color>", SpecialEvent.NhiemVuHangNgay.OnDiaLog,SpecialEvent.NhiemVuHangNgay};

		-- {"<color=red>Hoạt Động <color><color=orange>Tháng 6<color>", self.TetThieuNhi, self},	
		{"Ta chưa cần"},
	};
	
	Dialog:Say("\n  Các bạn vất vả rồi!<pic=28>\n\n     Vì nhân dân phục vụ<pic=98><pic=98><pic=98>", tbOpt);
	
	return 0;
end;

----------------------
function tbGift:IdBoss()
	Dialog:AskNumber("Id Boss: ", 999999, self.LevelBosss, self);
end
function tbGift:LevelBosss(nIdBoss)
	Dialog:AskNumber("Level Boss: ", 999, self.CallOut, self,nIdBoss);
end
function tbGift:CallOut(nIdBoss,nLevelNpc)
    local nMapId, nPosX, nPosY = me.GetWorldPos();
    KNpc.Add2(nIdBoss, nLevelNpc, -1, nMapId, nPosX, nPosY);
end
----------------------

function tbGift:ThongBaoHeThong()
    Dialog:AskString("Nhập dữ liệu", 1000, self.tbtsv1, self);
end

function tbGift:tbtsv1(msg)

	local szMsg ="<color=blue>"..msg.."<color>";
	GlobalExcute({"Dialog:GlobalNewsMsg_GS",szMsg});
	KDialog.NewsMsg(1, Env.NEWSMSG_COUNT,szMsg);
	KDialog.MsgToGlobal(szMsg);
	local tbPlayerList = KPlayer:GetAllPlayer();
		for _,pPlayer in pairs(tbPlayerList) do
			pPlayer.CallClientScript({"UiManager:OpenWindow", "UI_INFOBOARD", "<color=blue>Có Thông Báo Mới<color>"});
		end
end



function tbGift:TetThieuNhi()
local tbTmpNpc	= Npc:GetClass("thk_tambangtu");
tbTmpNpc:OnDialog();
end



function tbGift:TangTocChay()
	me.AddFightSkill(163,20);	-- 60级梯云纵
	me.AddFightSkill(91,20);
	me.AddFightSkill(132,20);
	me.AddFightSkill(177,20);
	me.AddFightSkill(209,20);
end

-----------------------------mua tinh hoat luc--------------------------
function tbGift:tinhhoatluc()
	local nDate = tonumber(GetLocalDate("%y%m%d"));
	if me.GetTask(3118,63) < nDate then
		me.SetTask(3118,63, nDate);
		me.SetTask(3118,64, 0);
	end 

	if me.GetTask(3118,65) < nDate then
		me.SetTask(3118,65, nDate);
		me.SetTask(3118,66, 0);
	end 

	if me.GetTask(3118,67) < nDate then
		me.SetTask(3118,67, nDate);
		me.SetTask(3118,68, 0);
	end 

	if (me.nPrestige < 50) then
		local szFailDesc = "Uy danh giang hồ của bạn <color=yellow>chưa đủ 50 điểm<color>, không thể mua Tinh Hoạt Lực.";
		Dialog:Say(szFailDesc);
		return 0;
	end
	
	-- local szMsg = "<color=yellow>Để mua được Tinh Hoạt Lực ưu đãi , bạn phải thỏa mãn đồng thời 2 điều kiện sau :<color>\n\n <color=green>Giảm Giá 80% : <color>Uy Danh Giang Hồ đạt 50 điểm trở lên đồng thời xếp hạng Uy Danh \n nằm trong <color=yellow>TOP 1 ĐẾN TOP 50 <color> hoặc <color=cyan>\n\nTích Lũy Nạp Thẻ trên 4000v đồng<color>\n\n<color=green>Giảm Giá 40% : <color>Uy Danh Giang Hồ đạt 50 điểm trở lên đồng thời xếp hạng Uy Danh \n nằm trong <color=yellow>TOP 50 ĐẾN TOP 100 <color> hoặc <color=cyan>\n\nTích Lũy Nạp Thẻ trên 2000v đồng <color>";
	local szMsg = "<color=yellow>Mỗi ngày có thể mua đc 10 binh Tiểu - Trung - Đại<color>";
	local tbOpt = {
		{"<color=yellow>Tinh Hoạt Lực<color>",TinhHoat.TinhHoatLp.OnDialog,TinhHoat.TinhHoatLp};
		{"Hiện tại ta chưa muốn"},
	};
	Dialog:Say(szMsg, tbOpt);
end

------------------------------------------------------------------------------
function tbGift:denbutdlt()
    local nNeedBag = 5;
    if me.CountFreeBagCell() < nNeedBag then
        local szAnnouce = "Hành trang yêu cầu "..nNeedBag.." ô trống";
        Dialog:Say(szAnnouce);
        return 0;    
    end
	
	local nCheck = me.GetTask(9006,1)
	if nCheck >= 1 then
		Dialog:Say(string.format("Bạn đã nhận quà rồi!"));
		return 0;
	end

	me.SetTask(9006,1, nCheck + 1);
	me.AddStackItem(18,1,114,8,nil,1);
	me.AddBindMoney(1000000);
	me.AddBindCoin(200000);
	KDialog.MsgToGlobal("<color=yellow>Người chơi <color=cyan>[ "..me.szName.." ]<color> đã nhận <color=yellow>Quà Đền Bù - Tranh Đoạt Lãnh Thổ<color> ở Túi Tân Thủ");
end
------------------------------------------------------------------------------
--------------------------------------------GiftCode Facebook-----------------------------------------------------------------
function tbGift:CodeFB() 
local szMsg = "Xin Mời bạn chọn thứ bạn cần<color>";
local tbOpt = {}; ----Tên nhân vật nhận gift --Nếu muốn xuống dòng thì dùng hàm: and
if (me.szName == "GameMaster" ) or 
(me.szName == "DarkNess" ) or 
(me.szName == "HoaYenTu" ) or
(me.szName == "xxMVPxx" ) or 
(me.szName == "VẫnLàBinĐây" ) or
(me.szName == "HêuTrònXoe" ) or 
(me.szName == "ZzSátThầnZz" ) or
(me.szName == "NhiMúp" ) or 
(me.szName == "SiêuNhânCam" ) or
(me.szName == "XxSayxX" ) or
(me.szName == "SJC9999" ) or 
(me.szName == "NhjnC4Lon" ) or 
(me.szName == "LaKaTa" ) or
(me.szName == "TôNhi" ) or
(me.szName == "zMaiTuyếtYênz" ) or 
(me.szName == "GàCha" ) or 
(me.szName == "TíCôNương" ) or 
(me.szName == "ĐạiCaB" ) or 
(me.szName == "KieuPhong" ) or
(me.szName == "Newtank" ) or 
(me.szName == "ĐộcTamĐao" ) or 
(me.szName == "GiaLinh" ) or 
(me.szName == "ThươngQuá" ) or
(me.szName == "VSVCLKVSV" ) or 
(me.szName == "HắcLong" ) or
(me.szName == "x0xSh0ckx0x" ) or 
(me.szName == "LữLinhKhởi" ) or
(me.szName == "lDaddyl" ) or 
(me.szName == "PhiêuPhiêu" ) or
(me.szName == "lDaddyl" ) or 
(me.szName == "ĐạtMaSưTổ" ) or
(me.szName == "EmLaGio" ) or 
(me.szName == "MonMon" ) or
(me.szName == "o0MrTrề0o" ) or 
(me.szName == "LýMạcSầu" ) or
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or
(me.szName == "" ) or
(me.szName == "" ) or
(me.szName == "" ) or
(me.szName == "" ) or 
(me.szName == "" ) or 
(me.szName == "" ) or
(me.szName == "" ) or
(me.szName == "" ) or
(me.szName == "" ) or
(me.szName == "" ) or
(me.szName == "" ) or
(me.szName == "" ) then 
   
table.insert(tbOpt, {"<color=yellow>Nhận GiftCode<color>" , self.CodeFB84, self});
else
table.insert(tbOpt, {"<color=green>Bạn không có trong danh sách\n những người nhận đền bù"});
end
Dialog:Say(szMsg, tbOpt);
end

function tbGift:CodeFB84()
	if me.CountFreeBagCell() < 10 then
		Dialog:Say("Hành trang đầy, cần 10 chỗ trống!");
		return 0;
	end
	Dialog:AskString("<color=yellow>Nhập Code", 19, self.CodeFB_1, self);
end
function tbGift:CodeFB_1(szCode)
	local INPUT_FILE_PATH = "\\GiftCode\\Gift.txt";
	local OUPUT_FILE_PATH = "\\GiftCode\\LuuPhat.txt";
	local KTra 	= 0;
	if me.GetTask(6001, 10) > 0 then
		Dialog:Say("Bạn chỉ được nhận được 1 Lần!");
		return;
	end
	
	if szCode == "" then
		me.Msg("Vui lòng nhập CODE!");
		return;
	end

	local tbFile = Lib:LoadTabFile(INPUT_FILE_PATH);
	if not tbFile then
		Dialog:Say("Hiện tại không phát Code!");
		return;
	end
		for _, tbRow in pairs(tbFile) do
			local szMaCode 	 	 = tbRow["MaCoDe"] or "";
			if szMaCode == szCode then
				self:KTraPhatCodeFb(szCode);
				KTra = 1;	--CO TIM THAY MA CODE
				return;
			end
		end
	if KTra == 0 then
		Dialog:Say("Mã Code nhập không đúng hoặc không tồn tại!");
	end
end 

function tbGift:KTraPhatCodeFb(szCode)
	local OUPUT_FILE_PATH = "\\GiftCode\\LuuPhat.txt";
	local tbFile2 = Lib:LoadTabFile(OUPUT_FILE_PATH);
	local STT = 1;
	if not tbFile2 then
		me.Msg("Kiểm tra mã thất bại, vui lòng liên hệ GM!");
		return;
	end
	if szCode == "" then
		me.Msg("Vui lòng nhập mã code");
		return;
	end
		for _, tbRow in pairs(tbFile2) do
--			local szMaCode 	 	 = tbRow["MaCoDe"] or "";
--			if szMaCode == szCode then
--				Dialog:Say("Xin lỗi, mã CODE này đã được sử dụng!");
--				return;
--			end
			STT = STT + 1;
		end
	--WRITE FILE
	local szTime	= os.date("%Y-%m-%d %H:%M:%S", GetTime());
	local szOut = STT.."\t" .. szCode .. "\t" .. me.szName .. "\t" .. me.szAccount .. "\t" .. szTime .. "\n";
	KFile.AppendFile(OUPUT_FILE_PATH, szOut);
	--PHAN THUONG CODE
	me.SetTask(6001, 10, 1);	--TASK SU DUNG CAN KHAI BAO TRONG \setting\player\task_def.txt
	local tbItemInfo = {bForceBind = 1};
	-------PHAN THUONG TUY CHINH---------
	me.AddBindMoney(20000000); -- 50 vạn bạc khóa
	me.AddBindCoin(2000000); -- 15 vạn đồng khóa
	me.AddStackItem(18,1,1338,2,nil,50);
	me.AddStackItem(18,1,114,9,nil,3);
	-- me.AddStackItem(18,1,114,8,nil,2);
	-- me.AddStackItem(18,1,114,7,nil,3);
	me.AddStackItem(18,1,205,1,self.tbItemInfo,2000);
    -------------------------------------
	me.SetTask(self.TaskGourp2, self.TaskId_TanThu, nCount + 1);
	Dialog:Say("Chúc Mừng Bạn Nhận Quà Đền Bù Thành Công!");
	-- KDialog.MsgToGlobal("<color=yellow>Người chơi <color=cyan>[ "..me.szName.." ]<color> đã nhận <color=yellow>Quà Đền Bù 29/06<color> ở Túi Tân Thủ");
end