-- ---------------------------------------------------------------------------
-- Cấp tài nguyên (vật phẩm và bạc) cho nhân vật Bot AI theo yêu cầu của tiến
-- trình Go.
--
-- KÊNH MỘT CHIỀU. Yêu cầu đến từ FILE trong thư mục bot-control trên máy
-- server, không đến từ bất kỳ gói tin nào của client. Người chơi thật không có
-- cách nào kích hoạt được đường này: họ không ghi được file trên server, và
-- script cũng không đăng ký bất cứ lệnh, NPC hay vật phẩm nào để gọi tới nó.
--
-- Cài đặt (2 bước):
--   1. Chép file này vào  \script\botai\bot_item_grant.lua
--   2. Thêm vào CUỐI file \script\preload\preload_gs.lua dòng:
--        Require("\\script\\botai\\bot_item_grant.lua");
--
-- Không phải gọi Start() bằng tay: file tự đăng ký với ServerEvent ở cuối, nên
-- GameServer khởi động là chạy. Phải đặt sau dòng Require serverevent.lua
-- (dòng 9 của preload_gs.lua), thêm vào cuối file là an toàn.
--
-- Năm lớp bảo vệ, phòng khi file yêu cầu bị sai hoặc bị can thiệp:
--   1. Chỉ cấp vật phẩm và mốc bạc nằm trong danh sách trắng bên dưới.
--   2. Chỉ cấp cho tên nhân vật có trong danh bạ bot do tiến trình Go ghi ra.
--   3. Chỉ cấp khi tiến trình Go còn NHỊP TIM tươi cho nhân vật đó.
--   4. Chặn số lượng mỗi lần và nhịp cấp cho mỗi nhân vật.
--   5. Bỏ qua yêu cầu quá cũ và yêu cầu trùng id.
--
-- Vì sao cần lớp 3: kiểm tra theo TÊN NHÂN VẬT là chưa đủ. Nếu một người thật
-- đăng nhập vào chính tài khoản của bot, họ điều khiển đúng nhân vật có tên
-- trong danh bạ và script này không phân biệt được. Nhịp tim đóng lỗ đó: nó chỉ
-- được ghi khi tiến trình Go đang giữ phiên game, mà một tài khoản chỉ đăng
-- nhập được một lần — người thật vào thì bot bị đẩy ra, nhịp tim tắt.
-- ---------------------------------------------------------------------------

-- KHÔNG tạo biến global mới: script\preload.lua khoá _G lại, biến global chỉ
-- hợp lệ khi được khai báo sẵn trong setting\scripttable.txt. Vì vậy gắn vào
-- module Item đã có sẵn, đúng cách qiankunfulogic.lua dùng Item.tbQianKunFu.
Item.tbBotItemGrant = Item.tbBotItemGrant or {};
local tb = Item.tbBotItemGrant;

tb.szRequestFile  = "\\bot-control\\grants.tsv";
tb.szRosterFile   = "\\bot-control\\bot_roster.tsv";
tb.szDoneFile     = "\\bot-control\\grants_done.tsv";
tb.szOnlineFile   = "\\bot-control\\bot_online.tsv";

tb.nPollSeconds   = 3;      -- nhịp quét file yêu cầu
tb.nMaxCount      = 5;      -- số lượng tối đa mỗi lần cấp
tb.nMaxAgeSeconds = 300;    -- yêu cầu cũ hơn mức này bị bỏ
tb.nPerRoleCd     = 60;     -- giãn cách tối thiểu giữa hai lần cấp cho một nhân vật
tb.nRosterReload  = 60;     -- chu kỳ nạp lại danh bạ bot
tb.nHeartbeatMax  = 20;     -- nhịp tim cũ hơn mức này coi như phiên bot đã chết
tb.nHeartbeatFutureSkew = 5;

-- Danh sách trắng vật phẩm được phép cấp. Khoá là "genre,detail,particular,level".
-- Hiện chỉ có Càn Khôn Phù loại 10 lần và 100 lần.
tb.tbAllowedItem = {
	["18,1,85,1"] = 1,
	["18,1,91,1"] = 1,
	["18,1,195,1"] = 1,
	["18,1,235,1"] = 1,
	["18,1,320,1"] = 1,
	["1,15,7,1"] = 1,
};

-- Danh sách trắng MỐC BẠC được phép nâng tới. Đúng hai hằng số của server:
-- Kin.CREATE_KIN_MONEY = 500000 và Tong.CREATE_TONG_MONEY = 3000000.
--
-- Là danh sách trắng chứ không phải khoảng giá trị: một kênh cấp tiền theo số
-- tuỳ ý không nên tồn tại, kể cả khi chỉ tiến trình Go mới ghi được file.
tb.tbAllowedCash = {
	[500000]  = 1,
	[3000000] = 1,
};

tb.nMaxCash       = 3000000;  -- trần cứng, kiểm lại lần nữa sau danh sách trắng
tb.nEarnReason    = 102;      -- Player.emKEARN_EVENT, dùng cho nhật ký tiền tệ

tb.tbProcessed   = tb.tbProcessed or {};   -- id yêu cầu đã xử lý
tb.tbLastGrant   = tb.tbLastGrant or {};   -- thời điểm cấp gần nhất theo tên nhân vật
tb.tbRoster      = tb.tbRoster or {};      -- danh bạ tên nhân vật bot
tb.tbOnline      = tb.tbOnline or {};      -- nhịp tim phiên game do Go ghi ra
tb.nRosterLoaded = 0;
tb.nRuntimeRevision = 2;
tb.nLogItem = tb.nLogItem or 0;
tb.nLogCash = tb.nLogCash or 0;
tb.nLogSummaryAt = tb.nLogSummaryAt or 0;

function tb:BridgeTime()
	local nNow = GetCurServerTime();
	if (not nNow or nNow <= 0) then
		return GetTime();
	end
	return nNow;
end

function tb:LogSummary(nNow)
	if (self.nLogSummaryAt <= 0) then
		self.nLogSummaryAt = nNow;
		return;
	end
	if (nNow - self.nLogSummaryAt < 60) then
		return;
	end
	if (self.nLogItem > 0 or self.nLogCash > 0) then
		print(string.format("[BotItemGrant] summary item=%d cash=%d",
			self.nLogItem, self.nLogCash));
	end
	self.nLogItem = 0;
	self.nLogCash = 0;
	self.nLogSummaryAt = nNow;
end

-- Start bật bộ đếm giờ quét file yêu cầu. Gọi một lần lúc GameServer khởi động.
function tb:Start()
	if (self.nTimerId and self.nStartedRevision == self.nRuntimeRevision) then
		return 1;
	end
	if (self.nTimerId) then
		Timer:Close(self.nTimerId);
		self.nTimerId = nil;
	end
	self:LoadRoster();
	self:LoadProcessed();
	self.nTimerId = Timer:Register(self.nPollSeconds * Env.GAME_FPS, self.OnTimer, self);
	self.nStartedRevision = self.nRuntimeRevision;
	local nClockDelta = self:BridgeTime() - GetTime();
	if (math.abs(nClockDelta) > self.nHeartbeatFutureSkew) then
		print(string.format("[BotItemGrant] clock_domain_warning delta=%d", nClockDelta));
	end
	print("[BotItemGrant] da bat, quet moi "..self.nPollSeconds.."s");
	return 1;
end

-- Stop tắt bộ đếm giờ, dùng khi cần vô hiệu hoá tính năng mà không khởi động lại server.
function tb:Stop()
	if (self.nTimerId) then
		Timer:Close(self.nTimerId);
		self.nTimerId = nil;
	end
	return 1;
end

-- LoadRoster nạp danh bạ tên nhân vật bot do tiến trình Go ghi ra.
--
-- Đây là lớp bảo vệ quan trọng nhất: dù file yêu cầu có ghi tên nào đi nữa,
-- vật phẩm chỉ được cấp cho tên nằm trong danh bạ này.
function tb:LoadRoster()
	self.tbRoster    = {};
	self.nRosterLoaded = GetTime();
	local tbFile = KLib.LoadTabFile(self.szRosterFile);
	if (not tbFile) then
		return 0;
	end
	local nCount = 0;
	for nRow = 2, #tbFile do
		local szName = tbFile[nRow][1];
		if (szName and szName ~= "") then
			self.tbRoster[szName] = 1;
			nCount = nCount + 1;
		end
	end
	return nCount;
end

-- LoadProcessed nạp lại danh sách yêu cầu đã xử lý từ file done.
--
-- Bắt buộc phải có: nếu chỉ nhớ trong RAM thì mỗi lần GameServer khởi động lại,
-- mọi dòng còn sót trong file yêu cầu sẽ được cấp lại một lần nữa.
function tb:LoadProcessed()
	local tbFile = KLib.LoadTabFile(self.szDoneFile);
	if (not tbFile) then
		return 0;
	end
	local nCount = 0;
	for nRow = 2, #tbFile do
		local szRequestId = tbFile[nRow][1];
		if (szRequestId and szRequestId ~= "") then
			self.tbProcessed[szRequestId] = 1;
			nCount = nCount + 1;
		end
	end
	return nCount;
end

-- LoadOnline nạp bảng nhịp tim do tiến trình Go ghi ra.
function tb:LoadOnline()
	self.tbOnline = {};
	local tbFile = KLib.LoadTabFile(self.szOnlineFile);
	if (not tbFile) then
		return 0;
	end
	for nRow = 2, #tbFile do
		local szName = tbFile[nRow][1];
		local nSeen  = tonumber(tbFile[nRow][2]);
		if (szName and szName ~= "" and nSeen) then
			self.tbOnline[szName] = nSeen;
		end
	end
	return 1;
end

-- IsBotSessionAlive cho biết tiến trình Go có đang thực sự giữ phiên game của
-- nhân vật này hay không.
function tb:IsBotSessionAlive(szRoleName, nNow)
	local nSeen = (self.tbOnline or {})[szRoleName];
	if (not nSeen) then
		return 0;
	end
	if (nNow - nSeen > self.nHeartbeatMax or nSeen - nNow > self.nHeartbeatFutureSkew) then
		return 0;
	end
	return 1;
end

-- OnTimer đọc file yêu cầu và xử lý những dòng chưa từng xử lý.
function tb:OnTimer()
	local nGameNow = GetTime();
	local nBridgeNow = self:BridgeTime();
	self:LogSummary(nGameNow);
	if (nGameNow - self.nRosterLoaded >= self.nRosterReload) then
		self:LoadRoster();
	end

	self:LoadOnline();
	-- Other GameServer processes may complete a request, so merge the shared
	-- done file before scanning the queue on every poll.
	self:LoadProcessed();

	local tbFile = KLib.LoadTabFile(self.szRequestFile);
	if (not tbFile) then
		return 1;
	end
	for nRow = 1, #tbFile do
		self:ProcessRow(tbFile[nRow], nGameNow, nBridgeNow);
	end
	return 1;
end

-- ProcessRow kiểm tra phần CHUNG của một dòng rồi giao cho hàm theo loại.
--
-- Hai định dạng cùng được hiểu, để bản script này chạy được với cả bản Go cũ:
--
--   v1  requestId  roleName  genre detail particular level  count  issuedAt   (9 cột)
--   v2  requestId  roleName  ITEM  genre detail particular level count issuedAt (10 cột)
--   v2  requestId  roleName  CASH  targetCash  issuedAt                        (6 cột)
function tb:ProcessRow(tbRow, nGameNow, nBridgeNow)
	if (not tbRow or #tbRow < 6) then
		return 0;
	end

	local szVersion   = tbRow[1];
	local szRequestId = tbRow[2];
	local szRoleName  = tbRow[3];
	local szKind, nIssuedAt;

	if (szVersion == "v1") then
		if (#tbRow < 9) then
			return 0;
		end
		szKind    = "ITEM";
		nIssuedAt = tonumber(tbRow[9]);
	elseif (szVersion == "v2") then
		szKind = tbRow[4];
		if (szKind == "ITEM") then
			if (#tbRow < 10) then
				return 0;
			end
			nIssuedAt = tonumber(tbRow[10]);
		elseif (szKind == "CASH") then
			nIssuedAt = tonumber(tbRow[6]);
		else
			return 0;
		end
	else
		return 0;
	end

	if (not szRequestId or szRequestId == "" or self.tbProcessed[szRequestId]) then
		return 0;   -- trùng id hoặc dòng hỏng
	end
	if (not szRoleName or szRoleName == "" or not nIssuedAt) then
		return 0;
	end

	-- Yêu cầu quá cũ: bỏ hẳn và đánh dấu đã xử lý để khỏi xét lại mỗi vòng.
	if (nBridgeNow - nIssuedAt > self.nMaxAgeSeconds or
		nIssuedAt - nBridgeNow > self.nMaxAgeSeconds) then
		self.tbProcessed[szRequestId] = 1;
		return 0;
	end

	-- Lớp 2: tên nhân vật phải có trong danh bạ bot.
	if (self.tbRoster[szRoleName] ~= 1) then
		self.tbProcessed[szRequestId] = 1;
		print("[BotItemGrant] tu choi ten ngoai danh ba bot: "..szRoleName);
		return 0;
	end

	-- Lớp 3: tiến trình Go phải đang giữ phiên game của nhân vật này.
	-- Không đánh dấu đã xử lý: nhịp tim có thể tươi lại ở vòng sau, còn nếu
	-- người thật đang đăng nhập thì yêu cầu sẽ hết hạn theo nMaxAgeSeconds.
	if (self:IsBotSessionAlive(szRoleName, nBridgeNow) ~= 1) then
		return 0;
	end

	-- Lớp 4: nhịp cấp cho mỗi nhân vật.
	local nLast = self.tbLastGrant[szRoleName] or 0;
	if (nGameNow - nLast < self.nPerRoleCd) then
		return 0;   -- chưa đánh dấu xử lý, để vòng sau xét lại
	end

	-- Nhân vật phải đang online TRÊN CHÍNH GameServer này. Nhiều GameServer cùng
	-- đọc một file; máy nào không có nhân vật đó thì bỏ qua, không đánh dấu, để
	-- máy đúng còn xử lý được.
	local nPlayerId = KGCPlayer.GetPlayerIdByName(szRoleName);
	if (not nPlayerId) then
		return 0;
	end
	local pPlayer = KPlayer.GetPlayerObjById(nPlayerId);
	if (not pPlayer) then
		return 0;
	end

	if (szKind == "CASH") then
		return self:ProcessCash(tbRow, szVersion, szRequestId, szRoleName, pPlayer, nGameNow);
	end
	return self:ProcessItem(tbRow, szVersion, szRequestId, szRoleName, pPlayer, nGameNow);
end

-- ProcessItem cấp vật phẩm. Cột đầu của phần dữ liệu lệch một ô giữa v1 và v2.
function tb:ProcessItem(tbRow, szVersion, szRequestId, szRoleName, pPlayer, nNow)
	local nBase = 4;
	if (szVersion == "v2") then
		nBase = 5;
	end

	local nGenre      = tonumber(tbRow[nBase]);
	local nDetail     = tonumber(tbRow[nBase + 1]);
	local nParticular = tonumber(tbRow[nBase + 2]);
	local nLevel      = tonumber(tbRow[nBase + 3]);
	local nCount      = tonumber(tbRow[nBase + 4]);

	if (not nGenre or not nDetail or not nParticular or not nLevel or not nCount) then
		return 0;
	end

	-- Lớp 1: vật phẩm phải nằm trong danh sách trắng.
	local szKey = string.format("%d,%d,%d,%d", nGenre, nDetail, nParticular, nLevel);
	if (self.tbAllowedItem[szKey] ~= 1) then
		self.tbProcessed[szRequestId] = 1;
		print("[BotItemGrant] tu choi vat pham ngoai danh sach trang: "..szKey);
		return 0;
	end
	if (nCount < 1 or nCount > self.nMaxCount) then
		self.tbProcessed[szRequestId] = 1;
		return 0;
	end

	local nGiven = 0;
	for i = 1, nCount do
		local pItem = pPlayer.AddItem(nGenre, nDetail, nParticular, nLevel);
		if (pItem) then
			nGiven = nGiven + 1;
		end
	end

	self.tbProcessed[szRequestId] = 1;
	self.tbLastGrant[szRoleName]  = nNow;
	self:AppendDone(szRequestId, szRoleName, "ITEM", szKey, nGiven);
	self.nLogItem = self.nLogItem + 1;
	return 1;
end

-- ProcessCash nâng số bạc thường của nhân vật lên một MỐC TUYỆT ĐỐI.
--
-- Cố ý không nhận "cộng thêm N": mốc tuyệt đối làm cho yêu cầu tự nó idempotent.
-- File bị đọc lại, hoặc bot gửi lại sau khi mất kết nối, thì delta bằng 0 chứ
-- không cộng thêm một lần nữa.
function tb:ProcessCash(tbRow, szVersion, szRequestId, szRoleName, pPlayer, nNow)
	local nTarget = tonumber(tbRow[5]);
	if (not nTarget) then
		return 0;
	end

	-- Lớp 1: mốc phải nằm trong danh sách trắng, rồi vẫn kiểm trần cứng lần nữa.
	if (self.tbAllowedCash[nTarget] ~= 1 or nTarget > self.nMaxCash) then
		self.tbProcessed[szRequestId] = 1;
		print("[BotItemGrant] tu choi moc bac ngoai danh sach trang: "..tostring(nTarget));
		return 0;
	end

	local nOldCash = pPlayer.nCashMoney;
	local nDelta   = nTarget - nOldCash;
	if (nDelta < 0) then
		nDelta = 0;
	end

	local nNewCash = nOldCash;
	if (nDelta > 0) then
		pPlayer.Earn(nDelta, self.nEarnReason);
		nNewCash = pPlayer.nCashMoney;
	end

	self.tbProcessed[szRequestId] = 1;
	self.tbLastGrant[szRoleName]  = nNow;
	self:AppendDone(szRequestId, szRoleName, "CASH", tostring(nTarget), nDelta);
	self.nLogCash = self.nLogCash + 1;
	return 1;
end

-- AppendDone ghi lại yêu cầu đã xử lý để tiến trình Go biết mà dọn file.
--
-- Đây chỉ là thông tin phụ: cách xác nhận chính của bot vẫn là thấy vật phẩm
-- xuất hiện trong túi qua gói đồng bộ của game.
function tb:AppendDone(szRequestId, szRoleName, szKind, szDetail, nGiven)
	if (not KFile.ReadTxtFile(self.szDoneFile)) then
		if (KFile.WriteFile(self.szDoneFile, "RequestId\tRoleName\tKind\tDetail\tGiven\n") ~= 1) then
			return 0;
		end
	end
	local szLine = string.format("%s\t%s\t%s\t%s\t%d\n",
		szRequestId, szRoleName, szKind, szDetail, nGiven);
	return KFile.AppendFile(self.szDoneFile, szLine);
end

-- Tự đăng ký chạy khi GameServer khởi động, theo đúng cách các module khác của
-- server đang dùng. Nhờ vậy việc cài chỉ còn chép file và thêm một dòng Require.
if (tb.nTimerId) then
	tb:Start();
end
ServerEvent:RegisterServerStartFunc(tb.Start, tb);
