-- Typed bot-only server operations. This bridge is intentionally separate
-- from bot_item_grant.lua so existing grants and cooldowns do not change.
Require("\\script\\item\\function\\repairequip.lua");
Require("\\script\\item\\function\\bookkarma.lua");
Require("\\script\\iDoctor\\BuaCuongHoa\\RutCuongHoa.lua");

Item.tbBotOperations = Item.tbBotOperations or {};
local tb = Item.tbBotOperations;

tb.szRequestFile = "\\bot-control\\bot_ops.tsv";
tb.szDoneFile = "\\bot-control\\bot_ops_done.tsv";
tb.szRosterFile = "\\bot-control\\bot_ops_roster.tsv";
tb.szPolicyFile = "\\bot-control\\bot_ops_policy.tsv";
tb.szOnlineFile = "\\bot-control\\bot_ops_online.tsv";
tb.szDailyFile = "\\bot-control\\bot_ops_daily.tsv";
tb.szEffectFile = "\\bot-control\\bot_ops_effects.tsv";
tb.szCraftBuySellFile = "\\setting\\shop\\buysell.txt";
tb.szCraftGoodsFile = "\\setting\\shop\\goods.txt";
tb.szCraftStuffFile = "\\setting\\item\\001\\other\\stuffitem.txt";
tb.szCraftBuySellFallback = "\\bot-data\\shop\\buysell.txt";
tb.szCraftGoodsFallback = "\\bot-data\\shop\\goods.txt";
tb.szCraftStuffFallback = "\\bot-data\\item\\stuffitem.txt";

tb.nPollSeconds = 3;
tb.nMaxPerPoll = 8;
tb.nMaxWorkPerPoll = 32;
tb.nMaxBookKarmaPerPoll = 32;
tb.nMaxBookKarmaTotal = 1000;
tb.nMaxAgeSeconds = 300;
tb.nHeartbeatMax = 20;
tb.nHeartbeatFutureSkew = 5;
tb.nRosterReload = 60;
tb.nLedgerReload = 15;
tb.nLedgerRetention = 3600;
tb.nDailyAmount = 22500;
tb.nMaxItemCount = 16;
tb.nMaxExchangeBatches = 8;
tb.nMaxCraftRecycleItems = 256;
tb.nMaxCraftRecycleDeletesPerPoll = 16;
tb.nCraftRecycleRate = 1000;
tb.nMaxMoneyTarget = 2147483647;
tb.nEarnReason = 102;
tb.nKimTeLevel = 3;
tb.nKimTeCapacity = 10000;
tb.EFFECT_PHASE_AUTHORIZED = 0;
tb.EFFECT_PHASE_MUTATION_INTENT = 10;
tb.EFFECT_PHASE_INPUT_APPLIED = 20;
tb.EFFECT_PHASE_OUTPUT_INTENT = 30;
tb.EFFECT_PHASE_OUTPUT_APPLIED = 40;
tb.EFFECT_PHASE_QUOTA_APPLIED = 50;
tb.EFFECT_PHASE_DONE = 100;

-- Independent GameServer copy of the canonical matrix in
-- bot-runtime/gsenhance/planner.go. Direct enhancement never trusts the bot's
-- material calculation; both copies must change together.
tb.tbEnhanceDetailClass = {
	[1] = "weapon", [2] = "weapon",
	[3] = "armor", [7] = "armor", [8] = "armor", [9] = "armor", [10] = "armor",
	[4] = "accessory", [5] = "accessory", [6] = "accessory", [11] = "accessory",
};
tb.tbEnhanceCanonical = {
	weapon = {
		[1] = "5:1", [2] = "5:1", [3] = "5:1", [4] = "5:3", [5] = "6:1",
		[6] = "5:2,6:1", [7] = "6:3", [8] = "8:1", [9] = "7:1,8:1",
		[10] = "8:2", [11] = "6:1,9:1", [12] = "7:3,8:1,10:1",
	},
	armor = {
		[1] = "5:1", [2] = "5:1", [3] = "5:1", [4] = "5:1", [5] = "5:1",
		[6] = "4:2,5:1", [7] = "5:3", [8] = "7:1", [9] = "4:1,5:1,7:1",
		[10] = "6:3,7:1", [11] = "8:1", [12] = "6:1,9:1",
	},
	accessory = {
		[1] = "5:1", [2] = "5:1", [3] = "5:1", [4] = "5:1", [5] = "4:1,5:1",
		[6] = "4:1,5:2", [7] = "5:1,6:1", [8] = "5:1,6:1,7:1",
		[9] = "4:1,5:1,6:2,7:1", [10] = "6:2,7:2",
		[11] = "6:2,7:1,8:1", [12] = "8:2,9:1",
	},
};

tb.tbProcessed = tb.tbProcessed or {};
tb.tbRoster = tb.tbRoster or {};
tb.tbOnline = tb.tbOnline or {};
tb.tbDailyBase = tb.tbDailyBase or {};
tb.tbDailyMemberDone = tb.tbDailyMemberDone or {};
tb.tbDailyTeamDone = tb.tbDailyTeamDone or {};
tb.tbEffects = tb.tbEffects or {};
tb.tbPendingEffects = tb.tbPendingEffects or {};
tb.tbRoleInFlight = tb.tbRoleInFlight or {};
tb.tbRuntimeFailed = tb.tbRuntimeFailed or {};
tb.nRuntimeRevision = 11;
tb.nRosterLoaded = 0;
tb.nLedgerLoaded = 0;
tb.nLogOK = tb.nLogOK or 0;
tb.nLogRejected = tb.nLogRejected or 0;
tb.nLogRetry = tb.nLogRetry or 0;
tb.nLogSummaryAt = tb.nLogSummaryAt or 0;

function tb:BridgeTime()
	local nNow = GetCurServerTime();
	if (not nNow or nNow <= 0) then
		return GetTime();
	end
	return nNow;
end

function tb:LogSummary(nNow)
	nNow = nNow or GetTime();
	if (self.nLogSummaryAt <= 0) then
		self.nLogSummaryAt = nNow;
		return;
	end
	if (nNow - self.nLogSummaryAt < 60) then
		return;
	end
	if (self.nLogOK > 0 or self.nLogRejected > 0 or self.nLogRetry > 0) then
		local nPending = 0;
		for _ in pairs(self.tbPendingEffects or {}) do
			nPending = nPending + 1;
		end
		print(string.format("[BotOperations] summary ok=%d rejected=%d retry=%d pending=%d",
			self.nLogOK, self.nLogRejected, self.nLogRetry, nPending));
	end
	self.nLogOK = 0;
	self.nLogRejected = 0;
	self.nLogRetry = 0;
	self.nLogSummaryAt = nNow;
end

function tb:Start()
	if (self.nTimerId and self.nStartedRevision == self.nRuntimeRevision) then
		return 1;
	end
	if (self.nTimerId) then
		Timer:Close(self.nTimerId);
		self.nTimerId = nil;
	end
	self:LoadRoster();
	self:LoadPolicy();
	self:LoadProcessed(GetTime());
	self:LoadDaily();
	self:LoadEffects(GetTime());
	if (self:LoadCraftShopCatalog() ~= 1) then
		print("[BotOperations] craft catalog disabled: "..(self.szCraftCatalogError or "unknown"));
	end
	if (self:BuildCraftRecycleCatalog() ~= 1) then
		print("[BotOperations] craft recycle catalog pending");
	end
	self.nLedgerLoaded = GetTime();
	self.nTimerId = Timer:Register(self.nPollSeconds * Env.GAME_FPS, self.OnTimer, self);
	self.nStartedRevision = self.nRuntimeRevision;
	local nClockDelta = self:BridgeTime() - GetTime();
	if (math.abs(nClockDelta) > self.nHeartbeatFutureSkew) then
		print(string.format("[BotOperations] clock_domain_warning delta=%d", nClockDelta));
	end
	print("[BotOperations] enabled, poll="..self.nPollSeconds.."s");
	return 1;
end

function tb:Stop()
	if (self.nTimerId) then
		Timer:Close(self.nTimerId);
		self.nTimerId = nil;
	end
	return 1;
end

function tb:LoadRoster()
	self.tbRoster = {};
	self.nRosterLoaded = GetTime();
	local tbFile = KLib.LoadTabFile(self.szRosterFile);
	if (not tbFile) then
		return 0;
	end
	local nCount = 0;
	for nRow = 2, #tbFile do
		local szName = tbFile[nRow][1];
		local nTeam = tonumber(tbFile[nRow][2]);
		local nPosition = tonumber(tbFile[nRow][3]);
		local szSessionToken = tbFile[nRow][4];
		if (szName and szName ~= "" and nTeam and nTeam > 0 and nPosition and
			nPosition >= 1 and nPosition <= 6 and self:IsValidSessionToken(szSessionToken)) then
			self.tbRoster[szName] = {
				nTeam = nTeam, nPosition = nPosition, szSessionToken = szSessionToken,
			};
			nCount = nCount + 1;
		end
	end
	return nCount;
end

function tb:LoadPolicy()
	local tbFile = KLib.LoadTabFile(self.szPolicyFile);
	if (not tbFile) then
		return 0;
	end
	for nRow = 2, #tbFile do
		local szKey = tbFile[nRow][1];
		local nValue = tonumber(tbFile[nRow][2]);
		if (szKey == "DailyResourceAmount" and nValue == 22500) then
			self.nDailyAmount = nValue;
		end
	end
	return 1;
end

function tb:LoadTabFileWithFallback(szPrimary, szFallback)
	local tbFile = KLib.LoadTabFile(szPrimary);
	if (not tbFile) then
		tbFile = KLib.LoadTabFile(szFallback);
	end
	return tbFile;
end

function tb:BuildTabHeader(tbRow)
	local tbHeader = {};
	for nIndex, szName in ipairs(tbRow or {}) do
		szName = string.gsub(szName or "", "^\239\187\191", "");
		if (szName ~= "") then
			tbHeader[szName] = nIndex;
		end
	end
	return tbHeader;
end

-- KLib.LoadTabFile can pad short operation rows to the widest request row.
function tb:NormalizeRequestRow(tbRow)
	if (type(tbRow) ~= "table") then
		return tbRow;
	end
	local nLast = #tbRow;
	while (nLast > 0) do
		local varCell = tbRow[nLast];
		if (varCell ~= nil and (type(varCell) ~= "string" or
			string.match(varCell, "^%s*$") == nil)) then
			break
		end
		nLast = nLast - 1;
	end
	if (nLast == #tbRow) then
		return tbRow;
	end
	local tbNormalized = {};
	for nIndex = 1, nLast do
		tbNormalized[nIndex] = tbRow[nIndex];
	end
	return tbNormalized;
end

function tb:IsValidSessionToken(szToken)
	return type(szToken) == "string" and string.len(szToken) == 32 and
		string.match(szToken, "^[0-9a-f]+$") ~= nil;
end

function tb:CraftTemplateKey(nGenre, nDetail, nParticular, nLevel)
	return string.format("%d:%d:%d:%d", nGenre, nDetail, nParticular, nLevel);
end

function tb:LoadCraftShopCatalog()
	self.nCraftCatalogLoaded = -1;
	self.tbCraftShopGoods = nil;
	self.szCraftCatalogError = "craft_catalog_unavailable";
	local tbStuffFile = self:LoadTabFileWithFallback(
		self.szCraftStuffFile, self.szCraftStuffFallback);
	local tbGoodsFile = self:LoadTabFileWithFallback(
		self.szCraftGoodsFile, self.szCraftGoodsFallback);
	local tbBuySellFile = self:LoadTabFileWithFallback(
		self.szCraftBuySellFile, self.szCraftBuySellFallback);
	if (not tbStuffFile or not tbStuffFile[1] or not tbGoodsFile or not tbGoodsFile[1] or
		not tbBuySellFile or not tbBuySellFile[1]) then
		return 0;
	end

	local tbStuffHeader = self:BuildTabHeader(tbStuffFile[1]);
	local tbGoodsHeader = self:BuildTabHeader(tbGoodsFile[1]);
	local tbBuySellHeader = self:BuildTabHeader(tbBuySellFile[1]);
	for _, szColumn in ipairs({ "Genre", "DetailType", "ParticularType", "Level", "Price" }) do
		if (not tbStuffHeader[szColumn]) then
			self.szCraftCatalogError = "craft_stuff_header_invalid";
			return 0;
		end
	end
	for _, szColumn in ipairs({ "Id", "Genre", "DetailType", "ParticularType", "Level" }) do
		if (not tbGoodsHeader[szColumn]) then
			self.szCraftCatalogError = "craft_goods_header_invalid";
			return 0;
		end
	end
	if (not tbBuySellHeader.ShopId) then
		self.szCraftCatalogError = "craft_shop_header_invalid";
		return 0;
	end

	local tbPrices = {};
	for nRow = 2, #tbStuffFile do
		local tbData = tbStuffFile[nRow];
		local nGenre = tonumber(tbData[tbStuffHeader.Genre]);
		local nDetail = tonumber(tbData[tbStuffHeader.DetailType]);
		local nParticular = tonumber(tbData[tbStuffHeader.ParticularType]);
		local nLevel = tonumber(tbData[tbStuffHeader.Level]);
		local nPrice = tonumber(tbData[tbStuffHeader.Price]);
		if (nGenre and nDetail and nParticular and nLevel and nPrice and nPrice > 0) then
			tbPrices[self:CraftTemplateKey(nGenre, nDetail, nParticular, nLevel)] = nPrice;
		end
	end

	local tbGoods = {};
	for nRow = 2, #tbGoodsFile do
		local tbData = tbGoodsFile[nRow];
		local nGoodsId = tonumber(tbData[tbGoodsHeader.Id]);
		local nGenre = tonumber(tbData[tbGoodsHeader.Genre]);
		local nDetail = tonumber(tbData[tbGoodsHeader.DetailType]);
		local nParticular = tonumber(tbData[tbGoodsHeader.ParticularType]);
		local nLevel = tonumber(tbData[tbGoodsHeader.Level]);
		if (nGoodsId and nGenre and nDetail and nParticular and nLevel) then
			local szTemplate = self:CraftTemplateKey(nGenre, nDetail, nParticular, nLevel);
			local nPrice = tbPrices[szTemplate];
			if (nPrice and nPrice > 0) then
				tbGoods[nGoodsId] = { nPrice = nPrice, szTemplate = szTemplate };
			end
		end
	end

	local tbCatalog = {};
	local tbTemplateOwner = {};
	local nLoaded = 0;
	for nRow = 2, #tbBuySellFile do
		local tbData = tbBuySellFile[nRow];
		local nShopId = tonumber(tbData[tbBuySellHeader.ShopId]);
		if (nShopId and nShopId >= 16 and nShopId <= 20) then
			local tbShop = {};
			for nPosition = 1, 150 do
				local nColumn = tbBuySellHeader["Item"..nPosition];
				local nGoodsId = nColumn and tonumber(tbData[nColumn]);
				if (not nGoodsId or nGoodsId <= 0) then
					break
				end
				local tbGoodsData = tbGoods[nGoodsId];
				if (not tbGoodsData) then
					self.szCraftCatalogError = "craft_shop_goods_unpriced";
					return 0;
				end
				local szOwner = tbTemplateOwner[tbGoodsData.szTemplate];
				local szCurrent = nShopId..":"..nPosition;
				if (szOwner and szOwner ~= szCurrent) then
					self.szCraftCatalogError = "craft_shop_template_duplicate";
					return 0;
				end
				tbTemplateOwner[tbGoodsData.szTemplate] = szCurrent;
				tbShop[nGoodsId] = tbGoodsData;
				nLoaded = nLoaded + 1;
			end
			tbCatalog[nShopId] = tbShop;
		end
	end
	if (nLoaded <= 0) then
		self.szCraftCatalogError = "craft_catalog_empty";
		return 0;
	end
	self.tbCraftShopGoods = tbCatalog;
	self.szCraftCatalogError = nil;
	self.nCraftCatalogLoaded = 1;
	return 1;
end

function tb:LoadOnline()
	self.tbOnline = {};
	local tbFile = KLib.LoadTabFile(self.szOnlineFile);
	if (not tbFile) then
		return 0;
	end
	for nRow = 2, #tbFile do
		local szName = tbFile[nRow][1];
		local nSeen = tonumber(tbFile[nRow][2]);
		local szSessionToken = tbFile[nRow][3];
		if (szName and szName ~= "" and nSeen and self:IsValidSessionToken(szSessionToken)) then
			self.tbOnline[szName] = { nSeen = nSeen, szSessionToken = szSessionToken };
		end
	end
	return 1;
end

function tb:IsAlive(szName, nNow, szSessionToken)
	local tbHeartbeat = self.tbOnline[szName];
	if (not tbHeartbeat or tbHeartbeat.szSessionToken ~= szSessionToken or
		nNow - tbHeartbeat.nSeen > self.nHeartbeatMax or
		tbHeartbeat.nSeen - nNow > self.nHeartbeatFutureSkew) then
		return 0;
	end
	return 1;
end

function tb:LoadProcessed(nNow)
	local tbFile = KLib.LoadTabFile(self.szDoneFile);
	if (not tbFile) then
		return 0;
	end
	local tbProcessed = {};
	local nMinimum = (nNow or GetTime()) - self.nLedgerRetention;
	for szRequestId, nSeenAt in pairs(self.tbProcessed or {}) do
		nSeenAt = tonumber(nSeenAt) or 0;
		if (nSeenAt == 1 or nSeenAt >= nMinimum) then
			tbProcessed[szRequestId] = nSeenAt;
		end
	end
	for nRow = 2, #tbFile do
		local szRequestId = tbFile[nRow][1];
		local nDoneAt = tonumber(tbFile[nRow][6]) or 0;
		if (szRequestId and szRequestId ~= "" and (nDoneAt == 0 or nDoneAt >= nMinimum)) then
			tbProcessed[szRequestId] = nDoneAt > 0 and nDoneAt or (nNow or GetTime());
		end
	end
	self.tbProcessed = tbProcessed;
	return 1;
end

function tb:DailyMemberKey(szDay, nTeam, szRole)
	return szDay.."|"..nTeam.."|"..szRole;
end

function tb:DailyTeamKey(szDay, nTeam)
	return szDay.."|"..nTeam;
end

function tb:LoadDaily()
	local szToday = GetLocalDate("%Y%m%d");
	local tbFile = KLib.LoadTabFile(self.szDailyFile);
	if (not tbFile) then
		return 0;
	end
	local tbDailyBase = {};
	local tbDailyMemberDone = {};
	local tbDailyTeamDone = {};
	local szPrefix = szToday.."|";
	for szKey, tbBase in pairs(self.tbDailyBase or {}) do
		if (string.sub(szKey, 1, string.len(szPrefix)) == szPrefix) then
			tbDailyBase[szKey] = tbBase;
		end
	end
	for szKey, bDone in pairs(self.tbDailyMemberDone or {}) do
		if (string.sub(szKey, 1, string.len(szPrefix)) == szPrefix) then
			tbDailyMemberDone[szKey] = bDone;
		end
	end
	for szKey, bDone in pairs(self.tbDailyTeamDone or {}) do
		if (string.sub(szKey, 1, string.len(szPrefix)) == szPrefix) then
			tbDailyTeamDone[szKey] = bDone;
		end
	end
	for nRow = 2, #tbFile do
		local szKind = tbFile[nRow][1];
		local szDay = tbFile[nRow][2];
		local nTeam = tonumber(tbFile[nRow][3]);
		local szRole = tbFile[nRow][4] or "";
		if (szDay == szToday and szKind == "BASE" and nTeam and szRole ~= "") then
			local szKey = self:DailyMemberKey(szDay, nTeam, szRole);
			tbDailyBase[szKey] = {
				nGTP = tonumber(tbFile[nRow][7]),
				nMKP = tonumber(tbFile[nRow][8]),
			};
		elseif (szDay == szToday and szKind == "MEMBER_DONE" and nTeam and szRole ~= "") then
			tbDailyMemberDone[self:DailyMemberKey(szDay, nTeam, szRole)] = 1;
		elseif (szDay == szToday and szKind == "TEAM_DONE" and nTeam) then
			tbDailyTeamDone[self:DailyTeamKey(szDay, nTeam)] = 1;
		end
	end
	self.tbDailyBase = tbDailyBase;
	self.tbDailyMemberDone = tbDailyMemberDone;
	self.tbDailyTeamDone = tbDailyTeamDone;
	return 1;
end

function tb:LoadEffects(nNow)
	local tbFile = KLib.LoadTabFile(self.szEffectFile);
	if (not tbFile) then
		return 0;
	end
	local tbLatest = {};
	local nMinimum = (nNow or GetTime()) - self.nLedgerRetention;
	for nRow = 2, #tbFile do
		local szRequestId = tbFile[nRow][1];
		if (szRequestId and szRequestId ~= "") then
			local bPhased = #tbFile[nRow] >= 10;
			local nCreatedAt = tonumber(tbFile[nRow][bPhased and 10 or 9]) or 0;
			tbLatest[szRequestId] = {
				szRole = tbFile[nRow][2] or "",
				szOperation = tbFile[nRow][3] or "",
				szSignature = tbFile[nRow][4] or "",
				nBeforeA = tonumber(tbFile[nRow][5]) or 0,
				nTargetA = tonumber(tbFile[nRow][6]) or 0,
				nBeforeB = tonumber(tbFile[nRow][7]) or 0,
				nTargetB = tonumber(tbFile[nRow][8]) or 0,
				nPhase = bPhased and (tonumber(tbFile[nRow][9]) or 0) or 0,
				nCreatedAt = nCreatedAt > 0 and nCreatedAt or (nNow or GetTime()),
			};
		end
	end
	for szRequestId, tbEffect in pairs(self.tbEffects or {}) do
		local tbLoaded = tbLatest[szRequestId];
		local nMemoryTime = tonumber(tbEffect.nCreatedAt) or 0;
		local nLoadedTime = tbLoaded and (tonumber(tbLoaded.nCreatedAt) or 0) or 0;
		local nMemoryPhase = tonumber(tbEffect.nPhase) or 0;
		local nLoadedPhase = tbLoaded and (tonumber(tbLoaded.nPhase) or 0) or 0;
		if (not tbLoaded or nMemoryTime > nLoadedTime or
			(nMemoryTime == nLoadedTime and nMemoryPhase > nLoadedPhase)) then
			tbLatest[szRequestId] = tbEffect;
		end
	end
	local tbEffects = {};
	local tbPendingEffects = {};
	for szRequestId, tbEffect in pairs(tbLatest) do
		local nCreatedAt = tonumber(tbEffect.nCreatedAt) or 0;
		local nPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
		local bResumable = tbEffect.szOperation == "RECYCLE_CRAFT_ITEMS" or
			tbEffect.szOperation == "CRYSTAL_EXCHANGE" or
			tbEffect.szOperation == "ENHANCE_TRANSFER_DIRECT" or
			tbEffect.szOperation == "ENHANCE_EQUIPMENT_DIRECT" or
			tbEffect.szOperation == "RESET_SKILL_POINT" or
			tbEffect.szOperation == "SKILLBOOK_TRAIN";
		local bPending = bResumable and nPhase >= self.EFFECT_PHASE_MUTATION_INTENT and
			nPhase < self.EFFECT_PHASE_DONE;
		if (tbEffect.szOperation == "REPAIR_KIMTE" and (tonumber(tbEffect.nTargetB) or 0) < 0) then
			bPending = true;
		end
		if (bPending or nCreatedAt == 0 or nCreatedAt >= nMinimum) then
			tbEffects[szRequestId] = tbEffect;
			if (bResumable and nPhase >= self.EFFECT_PHASE_MUTATION_INTENT and
				(nPhase < self.EFFECT_PHASE_DONE or not self.tbProcessed[szRequestId])) then
				tbPendingEffects[szRequestId] = tbEffect;
			end
		end
	end
	self.tbEffects = tbEffects;
	self.tbPendingEffects = tbPendingEffects;
	return 1;
end

function tb:AppendFileWithHeader(szPath, szHeader, szLine)
	local szCurrent = KFile.ReadTxtFile(szPath);
	if (not szCurrent or szCurrent == "") then
		if (KFile.WriteFile(szPath, szHeader) ~= 1) then
			return 0;
		end
	end
	return KFile.AppendFile(szPath, szLine);
end

function tb:AppendDone(szRequestId, szRole, szOperation, szStatus, szDetail)
	local szHeader = "RequestId\tRoleName\tOperation\tStatus\tDetail\tUnixTime\n";
	local szLine = string.format("%s\t%s\t%s\t%s\t%s\t%d\n",
		szRequestId, szRole, szOperation, szStatus, szDetail or "", GetTime());
	return self:AppendFileWithHeader(self.szDoneFile, szHeader, szLine);
end

function tb:AppendDaily(szKind, szDay, nTeam, szRole, nBeforeGTP, nBeforeMKP, nTargetGTP, nTargetMKP)
	local szHeader = "Kind\tDay\tTeam\tRoleName\tBeforeGTP\tBeforeMKP\tTargetGTP\tTargetMKP\n";
	local szLine = string.format("%s\t%s\t%d\t%s\t%d\t%d\t%d\t%d\n",
		szKind, szDay, nTeam, szRole or "", nBeforeGTP or 0, nBeforeMKP or 0,
		nTargetGTP or 0, nTargetMKP or 0);
	return self:AppendFileWithHeader(self.szDailyFile, szHeader, szLine);
end

function tb:AppendEffect(szRequestId, szRole, szOperation, szSignature,
	nBeforeA, nTargetA, nBeforeB, nTargetB, nPhase)
	local szHeader = "RequestId\tRoleName\tOperation\tSignature\tBeforeA\tTargetA\tBeforeB\tTargetB\tPhase\tUnixTime\n";
	local szLine = string.format("%s\t%s\t%s\t%s\t%.0f\t%.0f\t%.0f\t%.0f\t%.0f\t%.0f\n",
		szRequestId, szRole, szOperation, szSignature, nBeforeA or 0, nTargetA or 0,
		nBeforeB or 0, nTargetB or 0, nPhase or 0, GetTime());
	return self:AppendFileWithHeader(self.szEffectFile, szHeader, szLine);
end

function tb:EnsureEffect(szRequestId, szRole, szOperation, szSignature,
	nBeforeA, nTargetA, nBeforeB, nTargetB)
	local tbEffect = self.tbEffects[szRequestId];
	if (tbEffect) then
		if (tbEffect.szRole ~= szRole or tbEffect.szOperation ~= szOperation or
			tbEffect.szSignature ~= szSignature) then
			return nil, "effect_signature_mismatch";
		end
		return tbEffect;
	end
	if (self:AppendEffect(szRequestId, szRole, szOperation, szSignature,
		nBeforeA, nTargetA, nBeforeB, nTargetB, self.EFFECT_PHASE_AUTHORIZED) ~= 1) then
		return nil, "effect_ledger_write_failed";
	end
	tbEffect = {
		szRole = szRole,
		szOperation = szOperation,
		szSignature = szSignature,
		nBeforeA = nBeforeA or 0,
		nTargetA = nTargetA or 0,
		nBeforeB = nBeforeB or 0,
		nTargetB = nTargetB or 0,
		nPhase = self.EFFECT_PHASE_AUTHORIZED,
		nCreatedAt = GetTime(),
	};
	self.tbEffects[szRequestId] = tbEffect;
	return tbEffect;
end

function tb:UpdateEffectPhase(szRequestId, tbEffect, nPhase)
	if (not tbEffect or nPhase < (tonumber(tbEffect.nPhase) or 0)) then
		return 0;
	end
	if (self:AppendEffect(szRequestId, tbEffect.szRole, tbEffect.szOperation,
		tbEffect.szSignature, tbEffect.nBeforeA, tbEffect.nTargetA,
		tbEffect.nBeforeB, tbEffect.nTargetB, nPhase) ~= 1) then
		return 0;
	end
	tbEffect.nPhase = nPhase;
	tbEffect.nCreatedAt = GetTime();
	self.tbEffects[szRequestId] = tbEffect;
	if ((tbEffect.szOperation == "RECYCLE_CRAFT_ITEMS" or
		tbEffect.szOperation == "CRYSTAL_EXCHANGE" or
		tbEffect.szOperation == "ENHANCE_TRANSFER_DIRECT" or
		tbEffect.szOperation == "ENHANCE_EQUIPMENT_DIRECT" or
		tbEffect.szOperation == "RESET_SKILL_POINT" or
		tbEffect.szOperation == "SKILLBOOK_TRAIN") and
		nPhase >= self.EFFECT_PHASE_MUTATION_INTENT) then
		self.tbPendingEffects[szRequestId] = tbEffect;
	end
	return 1;
end

function tb:BuildResetSkillSignature(nLevel, nFaction, nRoute, szBuildVersion, nGeneration)
	return string.format("reset:%d:%d:%d:%.0f:%s",
		nLevel, nFaction, nRoute, nGeneration, szBuildVersion);
end

function tb:ParseResetSkillSignature(szSignature)
	local nLevel, nFaction, nRoute, nGeneration, szBuildVersion = string.match(
		szSignature or "", "^reset:(%d+):(%d+):(%d+):(%d+):(.+)$");
	if (not nLevel) then
		return nil;
	end
	return {
		nLevel = tonumber(nLevel),
		nFaction = tonumber(nFaction),
		nRoute = tonumber(nRoute),
		nGeneration = tonumber(nGeneration),
		szBuildVersion = szBuildVersion,
	};
end

function tb:BuildBookTrainSignature(pItem)
	return string.format("booktrain:%.0f:%d:%d:%d:%d:%d",
		pItem.dwId, pItem.nGenre, pItem.nDetail, pItem.nParticular,
		pItem.nLevel, tonumber(pItem.nVersion) or 0);
end

function tb:ParseBookTrainSignature(szSignature)
	local nItemId, nGenre, nDetail, nParticular, nLevel, nVersion = string.match(
		szSignature or "", "^booktrain:(%d+):(%d+):(%d+):(%d+):(%d+):(%d+)$");
	if (not nItemId) then
		return nil;
	end
	return {
		nItemId = tonumber(nItemId),
		nGenre = tonumber(nGenre),
		nDetail = tonumber(nDetail),
		nParticular = tonumber(nParticular),
		nLevel = tonumber(nLevel),
		nVersion = tonumber(nVersion),
	};
end

function tb:Finish(szRequestId, szRole, szOperation, szStatus, szDetail)
	if (self:AppendDone(szRequestId, szRole, szOperation, szStatus, szDetail) ~= 1) then
		print(string.format("[BotOperations] receipt_write_failed request=%s role=%s op=%s",
			szRequestId, szRole, szOperation));
		return 0;
	end
	self.tbProcessed[szRequestId] = GetTime();
	self.tbPendingEffects[szRequestId] = nil;
	if (self.tbRoleInFlight[szRole] == szRequestId) then
		self.tbRoleInFlight[szRole] = nil;
	end
	if (szStatus == "OK") then
		self.nLogOK = self.nLogOK + 1;
	else
		self.nLogRejected = self.nLogRejected + 1;
		print(string.format("[BotOperations] %s role=%s op=%s status=%s detail=%s",
			szRequestId, szRole, szOperation, szStatus, szDetail or ""));
	end
	return 1;
end

function tb:BuildPendingEffectRow(szRequestId, tbEffect, nNow)
	if (tbEffect.szOperation == "ENHANCE_EQUIPMENT_DIRECT") then
		local tbMeta = self:ParseEnhanceEquipmentSignature(tbEffect.szSignature);
		if (not tbMeta) then
			return nil;
		end
		return { "v1", szRequestId, tbEffect.szRole, tbEffect.szOperation,
			tbMeta.nEquipmentId, tbMeta.nFromEnhance, tbMeta.nTargetEnhance,
			tbMeta.szCrystalIds, 0, nNow };
	elseif (tbEffect.szOperation == "ENHANCE_TRANSFER_DIRECT") then
		local tbMeta = self:ParseTransferSignature(tbEffect.szSignature);
		if (not tbMeta) then
			return nil;
		end
		return { "v1", szRequestId, tbEffect.szRole, tbEffect.szOperation,
			tbMeta.nOldId, tbMeta.nNewId, tbMeta.nExpectedEnhance, nNow };
	elseif (tbEffect.szOperation == "RECYCLE_CRAFT_ITEMS") then
		local tbMeta = self:ParseCraftRecycleSignature(tbEffect.szSignature);
		if (not tbMeta) then
			return nil;
		end
		return { "v1", szRequestId, tbEffect.szRole, tbEffect.szOperation,
			tbMeta.szItemIds, 0, 0, 0, 0, nNow };
	elseif (tbEffect.szOperation == "CRYSTAL_EXCHANGE") then
		local nFrom, nTo, nBind, nBatches, nSourceId = string.match(tbEffect.szSignature or "",
			"^exchange:(%d+):(%d+):(%d+):(%d+):(%d+)$");
		if (not nFrom) then
			nFrom, nTo, nBind, nBatches = string.match(tbEffect.szSignature or "",
				"^exchange:(%d+):(%d+):(%d+):(%d+)$");
			nSourceId = 0;
		end
		if (not nFrom) then
			return nil;
		end
		return { "v1", szRequestId, tbEffect.szRole, tbEffect.szOperation,
			tonumber(nFrom), tonumber(nTo), tonumber(nBind), tonumber(nBatches),
			tonumber(nSourceId) or 0, nNow };
	elseif (tbEffect.szOperation == "RESET_SKILL_POINT") then
		local tbMeta = self:ParseResetSkillSignature(tbEffect.szSignature);
		if (not tbMeta) then
			return nil;
		end
		return { "v1", szRequestId, tbEffect.szRole, tbEffect.szOperation,
			tbMeta.nLevel, tbMeta.nFaction, tbMeta.nRoute, tbMeta.szBuildVersion,
			tbMeta.nGeneration, nNow };
	elseif (tbEffect.szOperation == "SKILLBOOK_TRAIN") then
		if (not self:ParseBookTrainSignature(tbEffect.szSignature)) then
			return nil;
		end
		return { "v1", szRequestId, tbEffect.szRole, tbEffect.szOperation, 0, nNow };
	end
	return nil;
end

function tb:ProcessPendingEffects(nGameNow, nBridgeNow)
	local tbRequestIds = {};
	for szRequestId in pairs(self.tbPendingEffects or {}) do
		tbRequestIds[#tbRequestIds + 1] = szRequestId;
	end
	local nHandled = 0;
	local nWork = 0;
	for _, szRequestId in ipairs(tbRequestIds) do
		local tbEffect = self.tbPendingEffects[szRequestId];
		local tbRow = tbEffect and self:BuildPendingEffectRow(szRequestId, tbEffect, nBridgeNow);
		if (tbRow) then
			local bAttempted, nRowWork = self:ProcessRowProtected(tbRow, nGameNow, nBridgeNow);
			if (bAttempted == 1) then
				nHandled = nHandled + 1;
				nWork = nWork + math.max(1, tonumber(nRowWork) or 1);
				if (nHandled >= self.nMaxPerPoll or nWork >= self.nMaxWorkPerPoll) then
					break
				end
			end
		end
	end
	return nHandled, nWork;
end

function tb:OnTimer()
	local nGlobalDepth = Setting.tbGolbalObjStack and #Setting.tbGolbalObjStack or 0;
	local bCall, nResult = Lib:CallBack({ self.OnTimerUnsafe, self });
	if (bCall) then
		return nResult or 1;
	end
	while (Setting.tbGolbalObjStack and #Setting.tbGolbalObjStack > nGlobalDepth) do
		Setting:RestoreGlobalObj();
	end
	print(string.format("[BotOperations] timer_runtime_error error=%s", tostring(nResult or "unknown")));
	return 1;
end

function tb:OnTimerUnsafe()
	local nGameNow = GetTime();
	local nBridgeNow = self:BridgeTime();
	self:LogSummary(nGameNow);
	if (nGameNow - self.nRosterLoaded >= self.nRosterReload) then
		self:LoadRoster();
		self:LoadPolicy();
	end
	self:LoadOnline();
	if (nGameNow - self.nLedgerLoaded >= self.nLedgerReload) then
		self:LoadProcessed(nGameNow);
		self:LoadDaily();
		self:LoadEffects(nGameNow);
		self.nLedgerLoaded = nGameNow;
	end

	local nHandled, nWork = self:ProcessPendingEffects(nGameNow, nBridgeNow);
	if (nHandled >= self.nMaxPerPoll or nWork >= self.nMaxWorkPerPoll) then
		return 1;
	end
	local tbFile = KLib.LoadTabFile(self.szRequestFile);
	if (not tbFile) then
		return 1;
	end
	for nRow = 1, #tbFile do
		local bAttempted, nRowWork = self:ProcessRowProtected(tbFile[nRow], nGameNow, nBridgeNow);
		if (bAttempted == 1) then
			nHandled = nHandled + 1;
			nWork = nWork + math.max(1, tonumber(nRowWork) or 1);
			if (nHandled >= self.nMaxPerPoll or nWork >= self.nMaxWorkPerPoll) then
				break
			end
		end
	end
	return 1;
end

function tb:ProcessRowProtected(tbRow, nGameNow, nBridgeNow)
	local szRequestId = tbRow and tbRow[2];
	if (szRequestId and self.tbRuntimeFailed[szRequestId]) then
		return 0;
	end
	local nGlobalDepth = Setting.tbGolbalObjStack and #Setting.tbGolbalObjStack or 0;
	local bCall, bAttempted, nRowWork = Lib:CallBack({
		self.ProcessRow, self, tbRow, nGameNow, nBridgeNow });
	if (bCall) then
		return bAttempted, nRowWork;
	end
	while (Setting.tbGolbalObjStack and #Setting.tbGolbalObjStack > nGlobalDepth) do
		Setting:RestoreGlobalObj();
	end
	local szRole = tbRow and tbRow[3] or "";
	local szOperation = tbRow and tbRow[4] or "";
	print(string.format("[BotOperations] runtime_error request=%s role=%s op=%s error=%s",
		tostring(szRequestId or ""), tostring(szRole), tostring(szOperation), tostring(bAttempted or "unknown")));
	if (szRequestId and szRequestId ~= "" and szRole ~= "" and szOperation ~= "" and
		not self.tbProcessed[szRequestId] and not self.tbEffects[szRequestId]) then
		self:Finish(szRequestId, szRole, szOperation, "REJECTED", "runtime_error");
	else
		self.tbRuntimeFailed[szRequestId or ""] = 1;
	end
	return 1, 1;
end

function tb:ProcessRow(tbRow, nGameNow, nBridgeNow)
	tbRow = self:NormalizeRequestRow(tbRow);
	if (not tbRow or #tbRow < 6 or (tbRow[1] ~= "v1" and tbRow[1] ~= "v2")) then
		return 0;
	end
	local szVersion = tbRow[1];
	local szRequestId = tbRow[2];
	local szRole = tbRow[3];
	local szOperation = tbRow[4];
	local nIssuedAt = tonumber(tbRow[#tbRow]);
	if (not szRequestId or szRequestId == "" or self.tbProcessed[szRequestId]) then
		return 0;
	end
	if (not szRole or szRole == "" or not szOperation or not nIssuedAt) then
		return 0;
	end
	local tbExistingEffect = self.tbEffects[szRequestId];
	if (tbExistingEffect and (tbExistingEffect.szRole ~= szRole or
		tbExistingEffect.szOperation ~= szOperation)) then
		return 0;
	end
	local nExistingPhase = tbExistingEffect and
		(tonumber(tbExistingEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED) or 0;
	local bAuthorizedResume = tbExistingEffect and
		(szOperation == "RECYCLE_CRAFT_ITEMS" or szOperation == "CRYSTAL_EXCHANGE" or
			szOperation == "ENHANCE_TRANSFER_DIRECT" or
			szOperation == "ENHANCE_EQUIPMENT_DIRECT" or
			szOperation == "RESET_SKILL_POINT" or
			szOperation == "SKILLBOOK_TRAIN") and
		nExistingPhase >= self.EFFECT_PHASE_MUTATION_INTENT and 1 or 0;
	if ((nBridgeNow - nIssuedAt > self.nMaxAgeSeconds or
		nIssuedAt - nBridgeNow > self.nMaxAgeSeconds) and
		not tbExistingEffect) then
		self:Finish(szRequestId, szRole, szOperation, "REJECTED", "expired");
		return 1, 1;
	end
	local tbOperationRow = tbRow;
	local szSessionToken;
	if (szVersion == "v2") then
		if (#tbRow >= 7 and self:IsValidSessionToken(tbRow[5])) then
			szSessionToken = tbRow[5];
			tbOperationRow = { "v1", szRequestId, szRole, szOperation };
			for nIndex = 6, #tbRow do
				tbOperationRow[#tbOperationRow + 1] = tbRow[nIndex];
			end
		elseif (bAuthorizedResume == 1) then
			return 0;
		end
	end
	if (bAuthorizedResume ~= 1) then
		if (szVersion ~= "v2" or not szSessionToken) then
			self:Finish(szRequestId, szRole, szOperation, "REJECTED", "bot_session_required");
			return 1, 1;
		end
		local tbRosterRole = self.tbRoster[szRole];
		if (not tbRosterRole or tbRosterRole.szSessionToken ~= szSessionToken) then
			self:LoadRoster();
			tbRosterRole = self.tbRoster[szRole];
		end
		if (not tbRosterRole) then
			self:Finish(szRequestId, szRole, szOperation, "REJECTED", "role_not_in_roster");
			return 1, 1;
		end
		if (tbRosterRole.szSessionToken ~= szSessionToken) then
			self:Finish(szRequestId, szRole, szOperation, "REJECTED", "bot_session_mismatch");
			return 1, 1;
		end
		if (self:IsAlive(szRole, nBridgeNow, szSessionToken) ~= 1) then
			self:LoadOnline();
			if (self:IsAlive(szRole, nBridgeNow, szSessionToken) ~= 1) then
				return 0;
			end
		end
	end

	local nPlayerId = KGCPlayer.GetPlayerIdByName(szRole);
	if (not nPlayerId) then
		return 0;
	end
	local pPlayer = KPlayer.GetPlayerObjById(nPlayerId);
	if (not pPlayer) then
		return 0;
	end
	if (szOperation == "RECYCLE_CRAFT_ITEMS" or szOperation == "ENHANCE_TRANSFER_DIRECT" or
		szOperation == "ENHANCE_EQUIPMENT_DIRECT" or szOperation == "CRYSTAL_EXCHANGE" or
		szOperation == "RESET_SKILL_POINT" or szOperation == "SKILLBOOK_TRAIN") then
		local szActiveRequest = self.tbRoleInFlight[szRole];
		if (szActiveRequest and szActiveRequest ~= szRequestId) then
			return 0;
		end
		self.tbRoleInFlight[szRole] = szRequestId;
	end

	local bOK, szDetail, nWork, bRetry;
	if (szOperation == "LIFESKILL_LEVEL") then
		bOK, szDetail = self:ProcessLifeSkill(pPlayer, tbOperationRow);
	elseif (szOperation == "PARTY_DAILY_RESOURCE") then
		bOK, szDetail, nWork = self:ProcessDailyResource(pPlayer, tbOperationRow, nBridgeNow);
	elseif (szOperation == "CRAFT_GOODS_CASH") then
		bOK, szDetail = self:ProcessCraftGoodsCash(pPlayer, tbOperationRow);
	elseif (szOperation == "REPAIR_KIMTE") then
		bOK, szDetail, nWork, bRetry = self:ProcessKimTe(pPlayer, tbOperationRow, szRequestId);
	elseif (szOperation == "RECYCLE_CRAFT_ITEMS") then
		bOK, szDetail, nWork, bRetry = self:ProcessCraftRecycle(
			pPlayer, tbOperationRow, szRequestId);
	elseif (szOperation == "CRYSTAL_EXCHANGE") then
		bOK, szDetail, nWork, bRetry = self:ProcessCrystalExchange(pPlayer, tbOperationRow, szRequestId);
	elseif (szOperation == "ENHANCE_EQUIPMENT_DIRECT") then
		bOK, szDetail, nWork, bRetry = self:ProcessEnhanceEquipmentDirect(
			pPlayer, tbOperationRow, szRequestId);
	elseif (szOperation == "ENHANCE_TRANSFER_DIRECT") then
		bOK, szDetail, nWork, bRetry = self:ProcessEnhanceTransferDirect(pPlayer, tbOperationRow, szRequestId);
	elseif (szOperation == "RESET_SKILL_POINT") then
		bOK, szDetail, nWork, bRetry = self:ProcessResetSkillPoint(
			pPlayer, tbOperationRow, szRequestId);
	elseif (szOperation == "SKILLBOOK_PURCHASE") then
		bOK, szDetail, nWork = self:ProcessSkillBookPurchase(pPlayer, tbOperationRow);
	elseif (szOperation == "SKILLBOOK_TRAIN") then
		bOK, szDetail, nWork, bRetry = self:ProcessSkillBookTrain(
			pPlayer, tbOperationRow, szRequestId);
	else
		self:Finish(szRequestId, szRole, szOperation, "REJECTED", "operation_not_allowed");
		return 1, 1;
	end
	if (bRetry == 1) then
		self.nLogRetry = self.nLogRetry + 1;
		return 1, nWork or 1;
	end
	self:Finish(szRequestId, szRole, szOperation, bOK == 1 and "OK" or "REJECTED", szDetail);
	return 1, nWork or 1;
end

function tb:ProcessLifeSkill(pPlayer, tbRow)
	local nRecipeId = tonumber(tbRow[5]);
	if (not nRecipeId or nRecipeId < 1 or nRecipeId > 65535 or
		nRecipeId ~= math.floor(nRecipeId)) then
		return 0, "invalid_lifeskill_recipe_request";
	end
	local tbRecipe = LifeSkill.tbRecipeDatas and LifeSkill.tbRecipeDatas[nRecipeId];
	if (not tbRecipe) then
		return 0, "lifeskill_recipe_not_loaded";
	end
	local nSkillId = tonumber(tbRecipe.Belong);
	local nTarget = tonumber(tbRecipe.SkillLevel);
	local tbSkillData = nSkillId and LifeSkill.tbLifeSkillDatas and
		LifeSkill.tbLifeSkillDatas[nSkillId];
	if (not nSkillId or nSkillId < 1 or nSkillId ~= math.floor(nSkillId) or
		not nTarget or nTarget < 1 or nTarget ~= math.floor(nTarget) or
		not tbSkillData or nTarget > (tonumber(tbSkillData.MaxLevel) or 0)) then
		return 0, "lifeskill_recipe_data_invalid";
	end
	local nBefore = LifeSkill:GetSkillLevel(pPlayer, nSkillId);
	if (nBefore <= 0) then
		local tbSkill = LifeSkill:NewSkill(pPlayer, nSkillId, nTarget, 0);
		if (not tbSkill) then
			return 0, "lifeskill_create_failed";
		end
		pPlayer.SaveAddLifeSkill(nSkillId, nTarget, 0);
	elseif (nBefore < nTarget) then
		local tbPlayerSkills = LifeSkill:GetMyLifeSkill(pPlayer);
		local tbSkill = tbPlayerSkills and tbPlayerSkills.tbLifeSkills[nSkillId];
		if (not tbSkill) then
			return 0, "lifeskill_state_missing";
		end
		tbSkill.nLevel = nTarget;
		pPlayer.SaveLifeSkillLevel(nSkillId, nTarget);
	end
	local nAfter = LifeSkill:GetSkillLevel(pPlayer, nSkillId);
	if (nAfter < nTarget) then
		return 0, string.format("lifeskill_not_applied:%d:%d", nBefore, nAfter);
	end
	if (LifeSkill:HasLearnRecipe(pPlayer, nRecipeId) ~= 1) then
		LifeSkill:AddRecipe(pPlayer, nRecipeId, 0);
	end
	if (LifeSkill:HasLearnRecipe(pPlayer, nRecipeId) ~= 1) then
		return 0, string.format("lifeskill_recipe_not_applied:%d:%d", nSkillId, nRecipeId);
	end
	return 1, string.format("recipe=%d skill=%d before=%d target=%d after=%d known=1",
		nRecipeId, nSkillId, nBefore, nTarget, nAfter);
end

function tb:ProcessResetSkillPoint(pPlayer, tbRow, szRequestId)
	local nExpectedLevel = tonumber(tbRow[5]);
	local nExpectedFaction = tonumber(tbRow[6]);
	local nExpectedRoute = tonumber(tbRow[7]);
	local szBuildVersion = tbRow[8];
	local nGeneration = tonumber(tbRow[9]);
	if (not nExpectedLevel or nExpectedLevel < 1 or nExpectedLevel > 255 or
		nExpectedLevel ~= math.floor(nExpectedLevel) or not nExpectedFaction or
		nExpectedFaction < 1 or nExpectedFaction > 12 or
		nExpectedFaction ~= math.floor(nExpectedFaction) or not nExpectedRoute or
		nExpectedRoute < 1 or nExpectedRoute > 2 or
		nExpectedRoute ~= math.floor(nExpectedRoute) or type(szBuildVersion) ~= "string" or
		szBuildVersion == "" or szBuildVersion == "0" or not nGeneration or
		nGeneration < 1 or nGeneration ~= math.floor(nGeneration)) then
		return 0, "invalid_reset_skill_request";
	end
	if (pPlayer.nLevel ~= nExpectedLevel) then
		return 0, string.format("reset_skill_level_mismatch:%d:%d",
			nExpectedLevel, pPlayer.nLevel);
	end
	if (pPlayer.nFaction ~= nExpectedFaction) then
		return 0, string.format("reset_skill_faction_mismatch:%d:%d",
			nExpectedFaction, pPlayer.nFaction);
	end
	if (pPlayer.nRouteId ~= nExpectedRoute) then
		return 0, string.format("reset_skill_route_mismatch:%d:%d",
			nExpectedRoute, pPlayer.nRouteId or 0);
	end

	local szSignature = self:BuildResetSkillSignature(nExpectedLevel, nExpectedFaction,
		nExpectedRoute, szBuildVersion, nGeneration);
	local tbRequestEffect = self.tbEffects[szRequestId];
	if (tbRequestEffect and (tbRequestEffect.szRole ~= pPlayer.szName or
		tbRequestEffect.szOperation ~= "RESET_SKILL_POINT" or
		tbRequestEffect.szSignature ~= szSignature)) then
		return 0, "reset_skill_effect_mismatch";
	end

	local nMaxAppliedGeneration = 0;
	local tbEffect = nil;
	local szEffectRequestId = nil;
	local nEffectPhase = -1;
	for szKnownRequestId, tbKnownEffect in pairs(self.tbEffects or {}) do
		if (tbKnownEffect.szRole == pPlayer.szName and
			tbKnownEffect.szOperation == "RESET_SKILL_POINT") then
			local tbMeta = self:ParseResetSkillSignature(tbKnownEffect.szSignature);
			if (tbMeta) then
				local nKnownPhase = tonumber(tbKnownEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
				if (nKnownPhase >= self.EFFECT_PHASE_MUTATION_INTENT and
					tbMeta.nGeneration > nMaxAppliedGeneration) then
					nMaxAppliedGeneration = tbMeta.nGeneration;
				end
				if (tbMeta.nGeneration == nGeneration) then
					if (tbKnownEffect.szSignature ~= szSignature) then
						return 0, "reset_skill_generation_conflict";
					end
					if (nKnownPhase > nEffectPhase) then
						tbEffect = tbKnownEffect;
						szEffectRequestId = szKnownRequestId;
						nEffectPhase = nKnownPhase;
					end
				end
			end
		end
	end
	if (nGeneration < nMaxAppliedGeneration) then
		return 0, string.format("reset_skill_stale_generation:%.0f:%.0f",
			nGeneration, nMaxAppliedGeneration);
	end

	if (tbEffect and nEffectPhase >= self.EFFECT_PHASE_DONE) then
		return 1, string.format(
			"level=%d faction=%d route=%d generation=%.0f build=%s already_applied=1",
			nExpectedLevel, nExpectedFaction, nExpectedRoute, nGeneration,
			szBuildVersion), 1;
	end
	if (not tbEffect) then
		local szEffectError;
		tbEffect, szEffectError = self:EnsureEffect(szRequestId, pPlayer.szName,
			"RESET_SKILL_POINT", szSignature, nExpectedLevel, nExpectedFaction,
			nExpectedRoute, nGeneration);
		if (not tbEffect) then
			return 0, szEffectError or "reset_skill_effect_unavailable";
		end
		szEffectRequestId = szRequestId;
		nEffectPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
	end
	if (nEffectPhase < self.EFFECT_PHASE_MUTATION_INTENT) then
		if (self:UpdateEffectPhase(szEffectRequestId, tbEffect,
			self.EFFECT_PHASE_MUTATION_INTENT) ~= 1) then
			return 0, "reset_skill_intent_write_failed";
		end
	end

	-- A retry with the same generation cannot race allocation: the bot waits for
	-- this receipt before sending its first skill point.
	pPlayer.ResetFightSkillPoint();
	if (self:UpdateEffectPhase(szEffectRequestId, tbEffect, self.EFFECT_PHASE_DONE) ~= 1) then
		return 0, "reset_skill_done_receipt_pending", 1, 1;
	end
	return 1, string.format("level=%d faction=%d route=%d generation=%.0f build=%s applied=1",
		nExpectedLevel, nExpectedFaction, nExpectedRoute, nGeneration, szBuildVersion), 1;
end

function tb:CountPlayerTemplateOwned(pPlayer, nGenre, nDetail, nParticular, nLevel)
	local nCount = 0;
	for _, nRoom in ipairs(self:PlayerItemRooms()) do
		local tbIndexes = pPlayer.FindAllItem(nRoom) or {};
		for _, nIndex in ipairs(tbIndexes) do
			local pItem = KItem.GetItemObj(nIndex);
			if (pItem and pItem.nGenre == nGenre and pItem.nDetail == nDetail and
				pItem.nParticular == nParticular and pItem.nLevel == nLevel) then
				nCount = nCount + (tonumber(pItem.nCount) or 1);
			end
		end
	end
	return nCount;
end

function tb:ProcessSkillBookPurchase(pPlayer, tbRow)
	local nExpectedFaction = tonumber(tbRow[5]);
	local nExpectedRoute = tonumber(tbRow[6]);
	local nExpectedLevel = tonumber(tbRow[7]);
	if (not nExpectedFaction or nExpectedFaction < 1 or nExpectedFaction > 12 or
		nExpectedFaction ~= math.floor(nExpectedFaction) or not nExpectedRoute or
		nExpectedRoute < 1 or nExpectedRoute > 2 or
		nExpectedRoute ~= math.floor(nExpectedRoute) or not nExpectedLevel or
		nExpectedLevel < 1 or nExpectedLevel > 255 or
		nExpectedLevel ~= math.floor(nExpectedLevel)) then
		return 0, "invalid_skillbook_request";
	end
	if (pPlayer.nLevel ~= nExpectedLevel) then
		return 0, string.format("skillbook_level_mismatch:%d:%d",
			nExpectedLevel, pPlayer.nLevel);
	end
	if (pPlayer.nFaction ~= nExpectedFaction) then
		return 0, string.format("skillbook_faction_mismatch:%d:%d",
			nExpectedFaction, pPlayer.nFaction);
	end
	if (pPlayer.nRouteId ~= nExpectedRoute) then
		return 0, string.format("skillbook_route_mismatch:%d:%d",
			nExpectedRoute, pPlayer.nRouteId or 0);
	end

	local nGrade = 0;
	if (nExpectedLevel >= 100) then
		nGrade = 3;
	elseif (nExpectedLevel >= 70) then
		nGrade = 2;
	elseif (nExpectedLevel >= 20) then
		nGrade = 1;
	else
		return 0, "skillbook_level_below_minimum";
	end
	local nParticular = (nExpectedFaction - 1) * 2 + nExpectedRoute;
	local nOwnedBefore = self:CountPlayerTemplateOwned(
		pPlayer, 1, 14, nParticular, nGrade);
	if (nOwnedBefore > 0) then
		return 1, string.format(
			"template=1:14:%d:%d grade=%d owned=%d granted=0 already_owned=1",
			nParticular, nGrade, nGrade, nOwnedBefore), 1;
	end
	if (pPlayer.CountFreeBagCell() < 1 or
		self:CanAdd(pPlayer, 1, 14, nParticular, nGrade, 0, 1) ~= 1) then
		return 0, "skillbook_bag_full";
	end
	local pItem = pPlayer.AddItemEx(1, 14, nParticular, nGrade, { bMsg = 0 });
	local nOwnedAfter = self:CountPlayerTemplateOwned(
		pPlayer, 1, 14, nParticular, nGrade);
	if (not pItem or nOwnedAfter < 1) then
		return 0, "skillbook_add_not_applied";
	end
	return 1, string.format(
		"template=1:14:%d:%d grade=%d owned_before=0 owned_after=%d granted=1",
		nParticular, nGrade, nGrade, nOwnedAfter), 1;
end

function tb:ProcessSkillBookTrain(pPlayer, tbRow, szRequestId)
	local tbEffect = self.tbEffects[szRequestId];
	if (tbEffect and (tbEffect.szRole ~= pPlayer.szName or
		tbEffect.szOperation ~= "SKILLBOOK_TRAIN")) then
		return 0, "skillbook_train_effect_mismatch";
	end
	if (tbEffect and (tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED) >=
		self.EFFECT_PHASE_DONE) then
		return 1, string.format("item=%.0f already_applied=1", tbEffect.nBeforeA or 0), 1;
	end
	local nRecharge = pPlayer.GetTask(3028, 1);
	if (not nRecharge or nRecharge < 5000) then
		return 0, string.format("skillbook_train_task3028_below_min:%d", nRecharge or 0);
	end
	if (pPlayer.CountFreeBagCell() < 3) then
		return 0, "skillbook_train_bag_cells_below_min";
	end
	local pItem = pPlayer.GetEquip(Item.EQUIPPOS_BOOK);
	if (not pItem) then
		return 0, "skillbook_train_book_not_equipped";
	end
	local nBookLevel = tonumber(pItem.GetGenInfo(1)) or 0;
	local nBookKarma = tonumber(pItem.GetGenInfo(2)) or 0;
	local szSignature = self:BuildBookTrainSignature(pItem);
	if (tbEffect and tbEffect.szSignature ~= szSignature) then
		return 0, "skillbook_train_effect_mismatch";
	end
	if (not tbEffect) then
		local szEffectError;
		tbEffect, szEffectError = self:EnsureEffect(szRequestId, pPlayer.szName,
			"SKILLBOOK_TRAIN", szSignature, pItem.dwId, nBookLevel,
			nBookKarma, 0);
		if (not tbEffect) then
			return 0, szEffectError or "skillbook_train_effect_unavailable";
		end
	end
	local nPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
	if (nPhase >= self.EFFECT_PHASE_DONE) then
		return 1, string.format("item=%.0f book_level=%d karma=%d already_applied=1",
			pItem.dwId, nBookLevel, nBookKarma), 1;
	end
	local tbMeta = self:ParseBookTrainSignature(tbEffect.szSignature);
	if (not tbMeta or pItem.dwId ~= tbMeta.nItemId or pItem.nGenre ~= tbMeta.nGenre or
		pItem.nDetail ~= tbMeta.nDetail or pItem.nParticular ~= tbMeta.nParticular or
		pItem.nLevel ~= tbMeta.nLevel or (tonumber(pItem.nVersion) or 0) ~= tbMeta.nVersion or
		nBookLevel < (tonumber(tbEffect.nTargetA) or nBookLevel)) then
		return 0, "skillbook_train_equipped_book_changed";
	end
	if (nPhase < self.EFFECT_PHASE_MUTATION_INTENT) then
		if (self:UpdateEffectPhase(szRequestId, tbEffect,
			self.EFFECT_PHASE_MUTATION_INTENT) ~= 1) then
			return 0, "skillbook_train_intent_write_failed";
		end
	end

	local tbSkills = {};
	for nSlot = 17, 20 do
		local nSkillId = tonumber(pItem.GetExtParam(nSlot)) or 0;
		if (nSkillId > 0) then
			tbSkills[#tbSkills + 1] = {
				nId = nSkillId,
				nBefore = tonumber(pPlayer.GetSkillLevel(nSkillId)) or 0,
			};
		end
	end
	local nBeforeLevel = nBookLevel;
	local nBeforeKarma = nBookKarma;
	local nWork = 0;
	local nTotalWork = tonumber(tbEffect.nTargetB) or 0;
	local bProgress = false;
	while (nWork < self.nMaxBookKarmaPerPoll and nTotalWork < self.nMaxBookKarmaTotal) do
		pItem = pPlayer.GetEquip(Item.EQUIPPOS_BOOK);
		if (not pItem) then
			return 0, "skillbook_train_book_removed_during_work", math.max(1, nWork);
		end
		nBookLevel = tonumber(pItem.GetGenInfo(1)) or 0;
		nBookKarma = tonumber(pItem.GetGenInfo(2)) or 0;
		if (nBookLevel >= 100) then
			break;
		end
		local nOldLevel = nBookLevel;
		local nOldKarma = nBookKarma;
		local nNextTotalWork = nTotalWork + 1;
		if (self:AppendEffect(szRequestId, tbEffect.szRole, tbEffect.szOperation,
			tbEffect.szSignature, tbEffect.nBeforeA, tbEffect.nTargetA,
			tbEffect.nBeforeB, nNextTotalWork, self.EFFECT_PHASE_MUTATION_INTENT) ~= 1) then
			return 0, "skillbook_train_work_receipt_pending", math.max(1, nWork), 1;
		end
		nTotalWork = nNextTotalWork;
		tbEffect.nTargetB = nTotalWork;
		tbEffect.nPhase = self.EFFECT_PHASE_MUTATION_INTENT;
		tbEffect.nCreatedAt = GetTime();
		self.tbEffects[szRequestId] = tbEffect;
		self.tbPendingEffects[szRequestId] = tbEffect;
		if (Item:AddBookKarma(pPlayer, 3000) ~= 1) then
			return 0, "skillbook_train_karma_call_failed", math.max(1, nWork);
		end
		nWork = nWork + 1;
		pItem = pPlayer.GetEquip(Item.EQUIPPOS_BOOK);
		if (not pItem) then
			return 0, "skillbook_train_book_removed_after_work", math.max(1, nWork);
		end
		nBookLevel = tonumber(pItem.GetGenInfo(1)) or 0;
		nBookKarma = tonumber(pItem.GetGenInfo(2)) or 0;
		if (nBookLevel ~= nOldLevel or nBookKarma ~= nOldKarma) then
			bProgress = true;
		else
			-- AddBookKarma intentionally returns success when the character-level
			-- cap prevents progress; finish this request and retry after leveling.
			break;
		end
	end
	local tbSkillDetail = {};
	for _, tbSkill in ipairs(tbSkills) do
		tbSkillDetail[#tbSkillDetail + 1] = string.format("%d:%d>%d", tbSkill.nId,
			tbSkill.nBefore, tonumber(pPlayer.GetSkillLevel(tbSkill.nId)) or 0);
	end
	local szDetail = string.format("item=%.0f book_level=%d>%d karma=%d>%d work=%d total_work=%d skills=%s",
		pItem.dwId, nBeforeLevel, nBookLevel, nBeforeKarma, nBookKarma, nWork, nTotalWork,
		table.concat(tbSkillDetail, ","));
	if (nBookLevel >= 100 or not bProgress or nTotalWork >= self.nMaxBookKarmaTotal) then
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_DONE) ~= 1) then
			return 0, "skillbook_train_done_receipt_pending", math.max(1, nWork), 1;
		end
		return 1, szDetail..(nBookLevel >= 100 and " complete=1" or
			nTotalWork >= self.nMaxBookKarmaTotal and " work_limit=1000" or " blocked_level_cap=1"),
			math.max(1, nWork);
	end
	return 0, szDetail.." retry_budget=1", math.max(1, nWork), 1;
end

function tb:ConfiguredTeamSize(nTeam)
	local nCount = 0;
	for _, tbRole in pairs(self.tbRoster) do
		if (tbRole.nTeam == nTeam) then
			nCount = nCount + 1;
		end
	end
	return nCount;
end

function tb:ProcessDailyResource(pPlayer, tbRow, nBridgeNow)
	local nTeam = tonumber(tbRow[5]);
	local tbLeader = self.tbRoster[pPlayer.szName];
	if (not nTeam or not tbLeader or tbLeader.nTeam ~= nTeam or tbLeader.nPosition ~= 1) then
		return 0, "configured_leader_mismatch";
	end
	if (pPlayer.nTeamId <= 0 or pPlayer.IsCaptain() ~= 1) then
		return 0, "not_current_party_captain";
	end
	-- Do not rely on the periodic reload when a reconnect sends a request near
	-- another GameServer's completed write.
	self:LoadDaily();
	local szDay = GetLocalDate("%Y%m%d");
	local szTeamKey = self:DailyTeamKey(szDay, nTeam);
	if (self.tbDailyTeamDone[szTeamKey]) then
		return 1, "already_granted_today";
	end

	local tbMemberIds, nMemberCount = KTeam.GetTeamMemberList(pPlayer.nTeamId);
	if (not tbMemberIds) then
		return 0, "party_not_found";
	end
	nMemberCount = nMemberCount or #tbMemberIds;
	local nConfigured = self:ConfiguredTeamSize(nTeam);
	if (nConfigured < 1 or nMemberCount ~= nConfigured or nMemberCount > 6) then
		return 0, string.format("party_size_mismatch:%d:%d", nMemberCount, nConfigured);
	end

	local tbMembers = {};
	for _, nMemberId in ipairs(tbMemberIds) do
		local pMember = KPlayer.GetPlayerObjById(nMemberId);
		if (not pMember) then
			return 0, "party_member_not_on_this_gameserver";
		end
		local tbConfigured = self.tbRoster[pMember.szName];
		if (not tbConfigured or tbConfigured.nTeam ~= nTeam) then
			return 0, "party_contains_non_roster_member";
		end
		if (self:IsAlive(pMember.szName, nBridgeNow, tbConfigured.szSessionToken) ~= 1) then
			return 0, "party_member_bot_offline";
		end
		tbMembers[#tbMembers + 1] = pMember;
	end

	for _, pMember in ipairs(tbMembers) do
		local szMemberKey = self:DailyMemberKey(szDay, nTeam, pMember.szName);
		if (not self.tbDailyMemberDone[szMemberKey]) then
			local tbBase = self.tbDailyBase[szMemberKey];
			local bNewBase = 0;
			if (not tbBase) then
				tbBase = {
					nGTP = pMember.dwCurGTP + self.nDailyAmount,
					nMKP = pMember.dwCurMKP + self.nDailyAmount,
				};
				if (self:AppendDaily("BASE", szDay, nTeam, pMember.szName,
					pMember.dwCurGTP, pMember.dwCurMKP, tbBase.nGTP, tbBase.nMKP) ~= 1) then
					return 0, "daily_ledger_write_failed";
				end
				self.tbDailyBase[szMemberKey] = tbBase;
				bNewBase = 1;
			elseif (pMember.dwCurGTP < tbBase.nGTP or pMember.dwCurMKP < tbBase.nMKP) then
				-- The previous attempt may have granted resources and then lost its
				-- receipt. Topping up here could grant more than 22,500 after the
				-- member spends points, so leave the ambiguous state untouched.
				return 0, "daily_member_state_ambiguous";
			end
			if (bNewBase == 1) then
				pMember.ChangeCurGatherPoint(self.nDailyAmount);
				pMember.ChangeCurMakePoint(self.nDailyAmount);
			end
			if (pMember.dwCurGTP < tbBase.nGTP or pMember.dwCurMKP < tbBase.nMKP) then
				return 0, "daily_resource_not_applied";
			end
			if (self:AppendDaily("MEMBER_DONE", szDay, nTeam, pMember.szName, 0, 0,
				tbBase.nGTP, tbBase.nMKP) ~= 1) then
				return 0, "daily_member_receipt_failed";
			end
			self.tbDailyMemberDone[szMemberKey] = 1;
		end
	end

	if (self:AppendDaily("TEAM_DONE", szDay, nTeam, "", 0, 0, 0, 0) ~= 1) then
		return 0, "daily_team_receipt_failed";
	end
	self.tbDailyTeamDone[szTeamKey] = 1;
	return 1, string.format("team=%d members=%d gtp=%d mkp=%d", nTeam, nMemberCount,
		self.nDailyAmount, self.nDailyAmount), nMemberCount;
end

function tb:ProcessCraftGoodsCash(pPlayer, tbRow)
	local nShopId = tonumber(tbRow[5]);
	local nGoodsId = tonumber(tbRow[6]);
	local nCount = tonumber(tbRow[7]);
	if (not nShopId or nShopId < 16 or nShopId > 20 or
		nShopId ~= math.floor(nShopId) or not nGoodsId or nGoodsId < 1 or
		nGoodsId > 2147483647 or nGoodsId ~= math.floor(nGoodsId) or
		not nCount or nCount < 1 or nCount > self.nMaxItemCount or
		nCount ~= math.floor(nCount)) then
		return 0, "invalid_craft_goods_cash_request";
	end
	if (self.nCraftCatalogLoaded ~= 1 or not self.tbCraftShopGoods) then
		return 0, self.szCraftCatalogError or "craft_catalog_unavailable";
	end
	local tbShop = self.tbCraftShopGoods[nShopId];
	local tbGoods = tbShop and tbShop[nGoodsId];
	local nUnitPrice = tbGoods and tonumber(tbGoods.nPrice);
	if (not nUnitPrice or nUnitPrice <= 0 or nUnitPrice ~= math.floor(nUnitPrice)) then
		return 0, "craft_goods_not_in_verified_shop";
	end
	local nTarget = nUnitPrice * nCount;
	if (nTarget < 1 or nTarget > self.nMaxMoneyTarget or
		nTarget > pPlayer.GetMaxCarryMoney()) then
		return 0, "craft_goods_cash_target_too_large";
	end
	local nBefore = pPlayer.nCashMoney;
	local nDelta = nTarget - nBefore;
	if (nDelta > 0) then
		pPlayer.Earn(nDelta, self.nEarnReason);
	end
	if (pPlayer.nCashMoney < nTarget) then
		return 0, "craft_goods_cash_not_applied";
	end
	return 1, string.format(
		"shop=%d goods=%d template=%s count=%d unit=%d before=%d target=%d delta=%d after=%d",
		nShopId, nGoodsId, tbGoods.szTemplate, nCount, nUnitPrice, nBefore, nTarget,
		math.max(0, nDelta), pPlayer.nCashMoney);
end

function tb:CanAdd(pPlayer, nGenre, nDetail, nParticular, nLevel, nBind, nCount)
	local tbItem = {
		nGenre = nGenre, nDetail = nDetail, nParticular = nParticular, nLevel = nLevel,
		nSeries = -1, bBind = nBind, nCount = nCount,
	};
	return pPlayer.CanAddItemIntoBag(tbItem);
end

-- An authorized exchange owns the exact output target. Partial additions are
-- retained and resumed instead of rolled back, avoiding a second crash window.
function tb:AddItemsToTargetResumable(pPlayer, nGenre, nDetail, nParticular, nLevel,
	nCountBind, nAddBind, nTarget)
	local nCurrent = pPlayer.GetItemCountInBags(nGenre, nDetail, nParticular, nLevel, -1, nCountBind);
	local nNeed = nTarget - nCurrent;
	if (nNeed <= 0) then
		return 1, 0;
	end
	if (self:CanAdd(pPlayer, nGenre, nDetail, nParticular, nLevel, nAddBind, nNeed) ~= 1 or
		pPlayer.CountFreeBagCell() < nNeed) then
		return 0, 0, "item_target_bag_full";
	end
	local nCreated = 0;
	for nIndex = 1, nNeed do
		-- AddItemEx forwards bForceBind into KItem.AddPlayerItem, so binding is
		-- part of the native create operation and survives effect resumption.
		local pItem = pPlayer.AddItemEx(nGenre, nDetail, nParticular, nLevel,
			{ bForceBind = nAddBind, bMsg = 0 });
		if (not pItem) then
			return 0, nCreated, "item_add_pending";
		end
		nCreated = nCreated + 1;
	end
	local nAfter = pPlayer.GetItemCountInBags(
		nGenre, nDetail, nParticular, nLevel, -1, nCountBind);
	local nAdded = math.max(0, nAfter - nCurrent);
	if (nAfter ~= nTarget) then
		return 0, nAdded, "item_add_pending";
	end
	return 1, nAdded;
end

function tb:PlayerItemRooms()
	local tbRooms = { Item.ROOM_EQUIP };
	for _, nRoom in ipairs(Item.BAG_ROOM or {}) do
		tbRooms[#tbRooms + 1] = nRoom;
	end
	return tbRooms;
end

function tb:IsBagRoom(nRoom)
	for _, nBagRoom in ipairs(Item.BAG_ROOM or {}) do
		if (nRoom == nBagRoom) then
			return 1;
		end
	end
	return 0;
end

function tb:FindPlayerEquipmentById(pPlayer, nEquipmentId)
	for _, nRoom in ipairs(self:PlayerItemRooms()) do
		local tbIndexes = pPlayer.FindAllItem(nRoom) or {};
		for _, nIndex in ipairs(tbIndexes) do
			local pItem = KItem.GetItemObj(nIndex);
			if (pItem and pItem.dwId == nEquipmentId and pItem.IsEquip() == 1) then
				return pItem, nRoom;
			end
		end
	end
	return nil;
end

function tb:FindPlayerBagItemById(pPlayer, nItemId)
	for _, nRoom in ipairs(Item.BAG_ROOM or {}) do
		local tbIndexes = pPlayer.FindAllItem(nRoom) or {};
		for _, nIndex in ipairs(tbIndexes) do
			local pItem = KItem.GetItemObj(nIndex);
			if (pItem and pItem.dwId == nItemId) then
				return pItem, nRoom;
			end
		end
	end
	return nil;
end

-- Search every player-owned room before treating an intent-recorded runtime ID
-- as consumed. Moving a crystal out of the bag must never become a free input.
function tb:FindPlayerItemByIdAnyRoom(pPlayer, nItemId)
	local nRoomCount = tonumber(Item.ROOM_NUM) or 31;
	for nRoom = 0, nRoomCount - 1 do
		local tbIndexes = pPlayer.FindAllItem(nRoom) or {};
		for _, nIndex in ipairs(tbIndexes) do
			local pItem = KItem.GetItemObj(nIndex);
			if (pItem and pItem.dwId == nItemId) then
				return pItem, nRoom;
			end
		end
	end
	return nil;
end

function tb:CraftRecycleKey(nGenre, nDetail, nParticular, nLevel, nSeries)
	return string.format("%d:%d:%d:%d:%d",
		nGenre, nDetail, nParticular, nLevel, nSeries);
end

function tb:BuildCraftRecycleCatalog()
	if (not LifeSkill or type(LifeSkill.tbRecipeDatas) ~= "table") then
		return 0;
	end
	local tbAllowed = {};
	local tbProtected = {};
	local nProducts = 0;
	for _, tbRecipe in pairs(LifeSkill.tbRecipeDatas) do
		for _, tbProduct in ipairs(tbRecipe.tbProductSet or {}) do
			local tbItem = tbProduct.tbItem;
			local nGenre = tbItem and tonumber(tbItem[1]);
			local nDetail = tbItem and tonumber(tbItem[2]);
			local nParticular = tbItem and tonumber(tbItem[3]);
			local nLevel = tbItem and tonumber(tbItem[4]);
			local nRate = tonumber(tbProduct.nRate) or 0;
			if (nGenre and nGenre >= 1 and nGenre <= 4 and nDetail and nParticular and
				nLevel and nRate > 0) then
				local tbBase = KItem.GetItemBaseProp(nGenre, nDetail, nParticular, nLevel);
				if (tbBase) then
					local nSeries = tonumber(tbBase.nSeries) or 0;
					if (nSeries <= 0) then
						nSeries = tonumber(tbItem[6]) or 0;
					end
					local szKey = self:CraftRecycleKey(
						nGenre, nDetail, nParticular, nLevel, nSeries);
					if (nRate == 4) then
						tbProtected[szKey] = 1;
					else
						tbAllowed[szKey] = 1;
					end
					nProducts = nProducts + 1;
				end
			end
		end
	end
	if (nProducts < 1) then
		return 0;
	end
	for szKey in pairs(tbProtected) do
		tbAllowed[szKey] = nil;
	end
	self.tbCraftRecycleProducts = tbAllowed;
	self.tbCraftRecycleProtected = tbProtected;
	self.nCraftRecycleCatalogLoaded = 1;
	return 1;
end

function tb:ParseCraftRecycleIds(szItemIds)
	if (type(szItemIds) ~= "string" or szItemIds == "" or
		string.find(szItemIds, "[^0-9,]")) then
		return nil;
	end
	local tbIds = {};
	local tbSeen = {};
	for szId in string.gmatch(szItemIds, "[^,]+") do
		local nId = tonumber(szId);
		if (not nId or nId <= 0 or nId > 4294967295 or nId ~= math.floor(nId) or
			tbSeen[nId]) then
			return nil;
		end
		tbSeen[nId] = 1;
		tbIds[#tbIds + 1] = nId;
	end
	if (#tbIds < 1 or #tbIds > self.nMaxCraftRecycleItems) then
		return nil;
	end
	table.sort(tbIds);
	local tbParts = {};
	for _, nId in ipairs(tbIds) do
		tbParts[#tbParts + 1] = string.format("%.0f", nId);
	end
	if (table.concat(tbParts, ",") ~= szItemIds) then
		return nil;
	end
	return tbIds;
end

function tb:ValidateCraftRecycleItem(pPlayer, pItem, nRoom)
	if (not pItem or self:IsBagRoom(nRoom) ~= 1 or pItem.IsEquip() ~= 1 or
		pItem.nGenre < 1 or pItem.nGenre > 4) then
		return nil, "craft_recycle_item_not_bag_equipment";
	end
	if (pItem.nCustomType ~= Item.CUSTOM_TYPE_MAKER or
		tostring(pItem.szCustomString or "") ~= pPlayer.szName) then
		return nil, "craft_recycle_item_not_role_crafted";
	end
	if (pItem.IsBind() ~= 0) then
		return nil, "craft_recycle_item_bound";
	end
	local nEnhance = tonumber(pItem.nEnhTimes) or 0;
	if (nEnhance ~= 0) then
		return nil, "craft_recycle_item_enhanced";
	end
	local nStrengthen = tonumber(pItem.nStrengthen) or 0;
	if (nStrengthen ~= 0) then
		return nil, "craft_recycle_item_strengthened";
	end
	if (self.nCraftRecycleCatalogLoaded ~= 1 and self:BuildCraftRecycleCatalog() ~= 1) then
		return nil, "craft_recycle_catalog_unavailable";
	end
	local nSeries = tonumber(pItem.nSeries) or 0;
	local szKey = self:CraftRecycleKey(pItem.nGenre, pItem.nDetail,
		pItem.nParticular, pItem.nLevel, nSeries);
	if (self.tbCraftRecycleProtected and self.tbCraftRecycleProtected[szKey]) then
		return nil, "craft_recycle_four_percent_protected";
	end
	if (not self.tbCraftRecycleProducts or not self.tbCraftRecycleProducts[szKey]) then
		return nil, "craft_recycle_product_not_allowed";
	end
	local tbClass = Item.tbClass[pItem.szClass] or Item.tbClass["default"];
	if (not tbClass or not tbClass.GetChangeable or tbClass:GetChangeable(pItem) ~= 1) then
		return nil, "craft_recycle_item_not_changeable";
	end
	local nMakeCost = tonumber(pItem.nMakeCost) or 0;
	if (nMakeCost <= 0 or nMakeCost ~= math.floor(nMakeCost)) then
		return nil, "craft_recycle_make_cost_invalid";
	end
	return {
		nId = pItem.dwId, nGenre = pItem.nGenre, nDetail = pItem.nDetail,
		nParticular = pItem.nParticular, nLevel = pItem.nLevel, nSeries = nSeries,
		nBind = pItem.IsBind(), nEnhance = nEnhance, nStrengthen = nStrengthen,
		nMakeCost = nMakeCost,
	};
end

function tb:IsCraftRecycleSnapshot(pPlayer, pItem, nRoom, tbMeta)
	local tbCurrent, szError = self:ValidateCraftRecycleItem(pPlayer, pItem, nRoom);
	if (not tbCurrent) then
		return 0, szError;
	end
	if (tbCurrent.nId ~= tbMeta.nId or tbCurrent.nGenre ~= tbMeta.nGenre or
		tbCurrent.nDetail ~= tbMeta.nDetail or
		tbCurrent.nParticular ~= tbMeta.nParticular or
		tbCurrent.nLevel ~= tbMeta.nLevel or tbCurrent.nSeries ~= tbMeta.nSeries or
		tbCurrent.nBind ~= tbMeta.nBind or tbCurrent.nEnhance ~= tbMeta.nEnhance or
		tbCurrent.nStrengthen ~= tbMeta.nStrengthen or
		tbCurrent.nMakeCost ~= tbMeta.nMakeCost) then
		return 0, "craft_recycle_item_snapshot_changed";
	end
	return 1;
end

function tb:BuildCraftRecycleSignature(tbItems, nAward)
	local tbSorted = {};
	for _, tbItem in ipairs(tbItems or {}) do
		tbSorted[#tbSorted + 1] = tbItem;
	end
	table.sort(tbSorted, function(tbLeft, tbRight) return tbLeft.nId < tbRight.nId; end);
	local tbTokens = {};
	for _, tbItem in ipairs(tbSorted) do
		tbTokens[#tbTokens + 1] = string.format("%.0f-%d-%d-%d-%d-%d-%d-%d-%d-%.0f",
			tbItem.nId, tbItem.nGenre, tbItem.nDetail, tbItem.nParticular,
			tbItem.nLevel, tbItem.nSeries + 1, tbItem.nBind, tbItem.nEnhance,
			tbItem.nStrengthen, tbItem.nMakeCost);
	end
	return string.format("craftrecycle:%d:%s", nAward, table.concat(tbTokens, ","));
end

function tb:ParseCraftRecycleSignature(szSignature)
	local nAward, szTokens = string.match(szSignature or "", "^craftrecycle:(%d+):(.+)$");
	nAward = tonumber(nAward);
	if (not nAward or nAward < 1 or not szTokens) then
		return nil;
	end
	local tbItems = {};
	local tbSeen = {};
	local nTotalMakeCost = 0;
	for szToken in string.gmatch(szTokens, "[^,]+") do
		local nId, nGenre, nDetail, nParticular, nLevel, nSeriesPlus,
			nBind, nEnhance, nStrengthen, nMakeCost = string.match(szToken,
			"^(%d+)%-(%d+)%-(%d+)%-(%d+)%-(%d+)%-(%d+)%-(%d+)%-(%d+)%-(%d+)%-(%d+)$");
		nId = tonumber(nId);
		nGenre = tonumber(nGenre);
		nDetail = tonumber(nDetail);
		nParticular = tonumber(nParticular);
		nLevel = tonumber(nLevel);
		nSeriesPlus = tonumber(nSeriesPlus);
		nBind = tonumber(nBind);
		nEnhance = tonumber(nEnhance);
		nStrengthen = tonumber(nStrengthen);
		nMakeCost = tonumber(nMakeCost);
		if (not nId or nId <= 0 or nId > 4294967295 or tbSeen[nId] or
			not nGenre or nGenre < 1 or nGenre > 4 or not nDetail or not nParticular or
			not nLevel or not nSeriesPlus or nSeriesPlus < 1 or nBind ~= 0 or
			nEnhance ~= 0 or nStrengthen ~= 0 or not nMakeCost or nMakeCost <= 0) then
			return nil;
		end
		tbSeen[nId] = 1;
		tbItems[#tbItems + 1] = {
			nId = nId, nGenre = nGenre, nDetail = nDetail, nParticular = nParticular,
			nLevel = nLevel, nSeries = nSeriesPlus - 1, nBind = nBind,
			nEnhance = nEnhance, nStrengthen = nStrengthen, nMakeCost = nMakeCost,
		};
		nTotalMakeCost = nTotalMakeCost + nMakeCost;
	end
	if (#tbItems < 1 or #tbItems > self.nMaxCraftRecycleItems or
		math.floor(nTotalMakeCost / self.nCraftRecycleRate) ~= nAward) then
		return nil;
	end
	table.sort(tbItems, function(tbLeft, tbRight) return tbLeft.nId < tbRight.nId; end);
	if (self:BuildCraftRecycleSignature(tbItems, nAward) ~= szSignature) then
		return nil;
	end
	local tbIdParts = {};
	for _, tbItem in ipairs(tbItems) do
		tbIdParts[#tbIdParts + 1] = string.format("%.0f", tbItem.nId);
	end
	return {
		nAward = nAward, nTotalMakeCost = nTotalMakeCost, tbItems = tbItems,
		szItemIds = table.concat(tbIdParts, ","),
	};
end

function tb:ParseEnhanceCrystalIds(szCrystalIds)
	if (type(szCrystalIds) ~= "string" or szCrystalIds == "" or
		string.find(szCrystalIds, "[^0-9,]")) then
		return nil;
	end
	local tbIds = {};
	local tbSeen = {};
	for szId in string.gmatch(szCrystalIds, "[^,]+") do
		local nId = tonumber(szId);
		if (not nId or nId <= 0 or nId > 4294967295 or nId ~= math.floor(nId) or
			tbSeen[nId]) then
			return nil;
		end
		tbSeen[nId] = 1;
		tbIds[#tbIds + 1] = nId;
	end
	if (#tbIds < 1 or #tbIds > self.nMaxItemCount) then
		return nil;
	end
	local tbRoundTrip = {};
	for _, nId in ipairs(tbIds) do
		tbRoundTrip[#tbRoundTrip + 1] = string.format("%.0f", nId);
	end
	if (table.concat(tbRoundTrip, ",") ~= szCrystalIds) then
		return nil;
	end
	return tbIds;
end

function tb:CanonicalEnhanceCrystalIds(tbIds)
	local tbSorted = {};
	for _, nId in ipairs(tbIds or {}) do
		tbSorted[#tbSorted + 1] = nId;
	end
	table.sort(tbSorted, function(nLeft, nRight) return nLeft < nRight; end);
	local tbParts = {};
	for _, nId in ipairs(tbSorted) do
		tbParts[#tbParts + 1] = string.format("%.0f", nId);
	end
	return table.concat(tbParts, ",");
end

function tb:GetEnhanceCanonicalCounts(nDetail, nTargetEnhance)
	local szClass = self.tbEnhanceDetailClass[nDetail];
	local szPlan = szClass and self.tbEnhanceCanonical[szClass] and
		self.tbEnhanceCanonical[szClass][nTargetEnhance];
	if (not szPlan) then
		return nil;
	end
	local tbCounts = {};
	local nTotal = 0;
	for szToken in string.gmatch(szPlan, "[^,]+") do
		local nLevel, nCount = string.match(szToken, "^(%d+):(%d+)$");
		nLevel = tonumber(nLevel);
		nCount = tonumber(nCount);
		if (not nLevel or not nCount or nLevel < 1 or nLevel > 12 or nCount < 1) then
			return nil;
		end
		tbCounts[nLevel] = (tbCounts[nLevel] or 0) + nCount;
		nTotal = nTotal + nCount;
	end
	if (nTotal < 1 or nTotal > self.nMaxItemCount) then
		return nil;
	end
	return tbCounts, nTotal;
end

function tb:IsEnhanceEquipmentIdentity(pEquip, nRoom, tbMeta)
	return pEquip and nRoom == Item.ROOM_EQUIP and pEquip.IsEquip() == 1 and
		pEquip.dwId == tbMeta.nEquipmentId and pEquip.nGenre == tbMeta.nGenre and
		pEquip.nDetail == tbMeta.nDetail and pEquip.nParticular == tbMeta.nParticular and
		pEquip.nLevel == tbMeta.nLevel and
		(tonumber(pEquip.nSeries) or 0) == tbMeta.nSeries and
		(tonumber(pEquip.nRefineLevel) or 0) == tbMeta.nRefineLevel;
end

function tb:IsEnhanceEquipmentBefore(pEquip, nRoom, tbMeta)
	return self:IsEnhanceEquipmentIdentity(pEquip, nRoom, tbMeta) and
		pEquip.nEnhTimes == tbMeta.nFromEnhance and pEquip.IsBind() == tbMeta.nEquipBind;
end

function tb:IsEnhanceEquipmentApplied(pEquip, nRoom, tbMeta)
	local nExpectedBind = tbMeta.nForceBind == 1 and 1 or tbMeta.nEquipBind;
	return self:IsEnhanceEquipmentIdentity(pEquip, nRoom, tbMeta) and
		pEquip.nEnhTimes == tbMeta.nTargetEnhance and pEquip.IsBind() == nExpectedBind;
end

function tb:IsEnhanceCrystalSnapshot(pItem, nRoom, tbCrystal, bRequireBag)
	local nCount = pItem and (tonumber(pItem.nCount) or 1) or 0;
	local nParticular = tbCrystal.nBind == 1 and 114 or 1;
	return pItem and (bRequireBag ~= 1 or self:IsBagRoom(nRoom) == 1) and
		pItem.dwId == tbCrystal.nId and pItem.nGenre == 18 and pItem.nDetail == 1 and
		pItem.nParticular == nParticular and pItem.nLevel == tbCrystal.nLevel and
		pItem.IsBind() == tbCrystal.nBind and nCount == 1;
end

function tb:BuildEnhanceEquipmentSignature(nEquipmentId, nFromEnhance, nTargetEnhance,
	pEquip, tbCrystals, nForceBind)
	local tbSorted = {};
	for _, tbCrystal in ipairs(tbCrystals or {}) do
		tbSorted[#tbSorted + 1] = tbCrystal;
	end
	table.sort(tbSorted, function(tbLeft, tbRight) return tbLeft.nId < tbRight.nId; end);
	local tbTokens = {};
	for _, tbCrystal in ipairs(tbSorted) do
		tbTokens[#tbTokens + 1] = string.format("%.0f-%d-%d",
			tbCrystal.nId, tbCrystal.nLevel, tbCrystal.nBind);
	end
	return string.format(
		"enhance:%.0f:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%s",
		nEquipmentId, nFromEnhance, nTargetEnhance, pEquip.nGenre, pEquip.nDetail,
		pEquip.nParticular, pEquip.nLevel, (tonumber(pEquip.nSeries) or -1) + 1,
		tonumber(pEquip.nRefineLevel) or 0, pEquip.IsBind(), nForceBind,
		table.concat(tbTokens, ","));
end

function tb:ParseEnhanceEquipmentSignature(szSignature)
	local tbValues = { string.match(szSignature or "",
		"^enhance:(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(-?%d+):(%d+):(%d+):(.+)$") };
	if (#tbValues ~= 12) then
		return nil;
	end
	for nIndex = 1, 11 do
		tbValues[nIndex] = tonumber(tbValues[nIndex]);
	end
	local tbCrystals = {};
	local tbIds = {};
	local tbSeen = {};
	for szToken in string.gmatch(tbValues[12], "[^,]+") do
		local nId, nLevel, nBind = string.match(szToken, "^(%d+)%-(%d+)%-(%d+)$");
		nId = tonumber(nId);
		nLevel = tonumber(nLevel);
		nBind = tonumber(nBind);
		if (not nId or nId <= 0 or nId > 4294967295 or tbSeen[nId] or
			not nLevel or nLevel < 1 or nLevel > 12 or (nBind ~= 0 and nBind ~= 1)) then
			return nil;
		end
		tbSeen[nId] = 1;
		tbIds[#tbIds + 1] = nId;
		tbCrystals[#tbCrystals + 1] = { nId = nId, nLevel = nLevel, nBind = nBind };
	end
	if (#tbCrystals < 1 or #tbCrystals > self.nMaxItemCount or
		(tbValues[10] ~= 0 and tbValues[10] ~= 1) or
		(tbValues[11] ~= 0 and tbValues[11] ~= 1)) then
		return nil;
	end
	return {
		nEquipmentId = tbValues[1], nFromEnhance = tbValues[2], nTargetEnhance = tbValues[3],
		nGenre = tbValues[4], nDetail = tbValues[5], nParticular = tbValues[6],
		nLevel = tbValues[7], nSeries = tbValues[8] - 1, nRefineLevel = tbValues[9],
		nEquipBind = tbValues[10], nForceBind = tbValues[11], tbCrystals = tbCrystals,
		szCrystalIds = self:CanonicalEnhanceCrystalIds(tbIds),
	};
end

function tb:ValidateEnhanceEquipmentSnapshot(pPlayer, tbMeta)
	local pEquip, nEquipRoom = self:FindPlayerEquipmentById(pPlayer, tbMeta.nEquipmentId);
	if (not self:IsEnhanceEquipmentBefore(pEquip, nEquipRoom, tbMeta)) then
		return nil, "enhance_equipment_changed";
	end
	local tbCounts, nExpectedCount = self:GetEnhanceCanonicalCounts(
		tbMeta.nDetail, tbMeta.nTargetEnhance);
	if (not tbCounts or nExpectedCount ~= #tbMeta.tbCrystals) then
		return nil, "enhance_matrix_mismatch";
	end
	local tbActual = {};
	for _, tbCrystal in ipairs(tbMeta.tbCrystals) do
		local pCrystal, nCrystalRoom = self:FindPlayerItemByIdAnyRoom(pPlayer, tbCrystal.nId);
		if (not self:IsEnhanceCrystalSnapshot(pCrystal, nCrystalRoom, tbCrystal, 1)) then
			return nil, "enhance_crystal_changed_or_not_in_bag";
		end
		tbActual[tbCrystal.nLevel] = (tbActual[tbCrystal.nLevel] or 0) + 1;
	end
	for nLevel = 1, 12 do
		if ((tbActual[nLevel] or 0) ~= (tbCounts[nLevel] or 0)) then
			return nil, "enhance_matrix_mismatch";
		end
	end
	return pEquip;
end

function tb:BuildTransferSignature(nOldId, nNewId, nExpectedEnhance, tbContext, pOld, pNew)
	local tbPolicy = tbContext.tbPolicy or {};
	local bHighTransfer = tonumber(tbContext.bHighTransfer) or 0;
	local nQuotaTask = bHighTransfer == 1 and (tonumber(tbPolicy.nTask) or 0) or 0;
	local nQuotaBefore = bHighTransfer == 1 and
		(tonumber(tbContext.nQuotaBefore) or 0) or 0;
	return string.format(
		"transfer:%.0f:%.0f:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d",
		nOldId, nNewId, nExpectedEnhance, tbContext.nNewEnhanceBefore,
		nQuotaTask, nQuotaBefore, tbContext.nForceBind, bHighTransfer,
		pOld.nGenre, pOld.nDetail, pOld.nParticular,
		pOld.nLevel, (tonumber(pOld.nSeries) or -1) + 1, tonumber(pOld.nRefineLevel) or 0,
		pOld.IsBind(), pNew.nGenre, pNew.nDetail, pNew.nParticular, pNew.nLevel,
		(tonumber(pNew.nSeries) or -1) + 1, tonumber(pNew.nRefineLevel) or 0, pNew.IsBind());
end

function tb:ParseTransferSignature(szSignature)
	local tbValues = { string.match(szSignature or "",
		"^transfer:(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(-?%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(-?%d+):(%d+)$") };
	if (#tbValues ~= 22) then
		return nil;
	end
	for nIndex = 1, #tbValues do
		tbValues[nIndex] = tonumber(tbValues[nIndex]);
	end
	return {
		nOldId = tbValues[1], nNewId = tbValues[2], nExpectedEnhance = tbValues[3],
		nNewEnhanceBefore = tbValues[4], nQuotaTask = tbValues[5],
		nQuotaBefore = tbValues[6], nForceBind = tbValues[7], bHighTransfer = tbValues[8],
		nOldGenre = tbValues[9], nOldDetail = tbValues[10], nOldParticular = tbValues[11],
		nOldLevel = tbValues[12], nOldSeries = tbValues[13] - 1, nOldRefineLevel = tbValues[14],
		nOldBind = tbValues[15], nNewGenre = tbValues[16], nNewDetail = tbValues[17],
		nNewParticular = tbValues[18], nNewLevel = tbValues[19], nNewSeries = tbValues[20] - 1,
		nNewRefineLevel = tbValues[21], nNewBindBefore = tbValues[22],
	};
end

function tb:IsTransferSourceSnapshot(pItem, nRoom, tbMeta)
	return pItem and self:IsBagRoom(nRoom) == 1 and pItem.IsEquip() == 1 and
		pItem.dwId == tbMeta.nOldId and pItem.nGenre == tbMeta.nOldGenre and
		pItem.nDetail == tbMeta.nOldDetail and pItem.nParticular == tbMeta.nOldParticular and
		pItem.nLevel == tbMeta.nOldLevel and (tonumber(pItem.nSeries) or 0) == tbMeta.nOldSeries and
		(tonumber(pItem.nRefineLevel) or 0) == tbMeta.nOldRefineLevel and
		pItem.IsBind() == tbMeta.nOldBind and pItem.nEnhTimes == tbMeta.nExpectedEnhance;
end

function tb:IsTransferTargetIdentity(pItem, nRoom, tbMeta)
	return pItem and pItem.IsEquip() == 1 and pItem.dwId == tbMeta.nNewId and
		nRoom == Item.ROOM_EQUIP and
		pItem.nGenre == tbMeta.nNewGenre and pItem.nDetail == tbMeta.nNewDetail and
		pItem.nParticular == tbMeta.nNewParticular and pItem.nLevel == tbMeta.nNewLevel and
		(tonumber(pItem.nSeries) or 0) == tbMeta.nNewSeries and
		(tonumber(pItem.nRefineLevel) or 0) == tbMeta.nNewRefineLevel;
end

function tb:IsTransferTargetBefore(pItem, nRoom, tbMeta)
	return self:IsTransferTargetIdentity(pItem, nRoom, tbMeta) and
		pItem.nEnhTimes == tbMeta.nNewEnhanceBefore and pItem.IsBind() == tbMeta.nNewBindBefore;
end

function tb:IsTransferTargetApplied(pItem, nRoom, tbMeta)
	local nExpectedBind = tbMeta.nForceBind == 1 and 1 or tbMeta.nNewBindBefore;
	return self:IsTransferTargetIdentity(pItem, nRoom, tbMeta) and
		pItem.nEnhTimes == tbMeta.nExpectedEnhance and
		pItem.IsBind() == nExpectedBind;
end

function tb:QuoteKimTeRepair(pPlayer, pEquip)
	local nQuote, nAddDur, nResidualId, nResidualPoints;
	nQuote, nAddDur = Item:CalcItemRepairPrice(pEquip);
	if (nQuote and nQuote > 0 and nAddDur and nAddDur > 0) then
		for _, nRoom in ipairs(Item.BAG_ROOM or {}) do
			local tbIndexes = pPlayer.FindAllItem(nRoom) or {};
			for _, nIndex in ipairs(tbIndexes) do
				local pItem = KItem.GetItemObj(nIndex);
				if (pItem and pItem.szClass == "jinxi" and pItem.nGenre == 18 and
					pItem.nDetail == 1 and pItem.nParticular == 2 and
					pItem.nLevel >= 1 and pItem.nLevel <= 4) then
					local nPoints = pItem.GetGenInfo(1);
					if (nPoints and nPoints > 0) then
						local _, nResidualAddDur = Item:CalcItemRepairPrice(pEquip, nPoints);
						if (nResidualAddDur and nResidualAddDur > 0) then
							nResidualId = pItem.dwId;
							nResidualPoints = nPoints;
							break
						end
					end
				end
			end
			if (nResidualId) then
				break
			end
		end
	end
	return nQuote, nAddDur, nResidualId, nResidualPoints;
end

function tb:UpdateRepairEffect(szRequestId, tbEffect, nProvisionState)
	local nPhase = nProvisionState < 0 and self.EFFECT_PHASE_MUTATION_INTENT or
		self.EFFECT_PHASE_DONE;
	if (self:AppendEffect(szRequestId, tbEffect.szRole, tbEffect.szOperation,
		tbEffect.szSignature, tbEffect.nBeforeA, tbEffect.nTargetA,
		tbEffect.nBeforeB, nProvisionState, nPhase) ~= 1) then
		return 0;
	end
	tbEffect.nTargetB = nProvisionState;
	tbEffect.nPhase = nPhase;
	tbEffect.nCreatedAt = GetTime();
	self.tbEffects[szRequestId] = tbEffect;
	return 1;
end

function tb:ProcessKimTe(pPlayer, tbRow, szRequestId)
	local nEquipmentId = tonumber(tbRow[5]);
	if (not nEquipmentId or nEquipmentId < 1 or nEquipmentId > 4294967295 or
		nEquipmentId ~= math.floor(nEquipmentId)) then
		return 0, "invalid_kimte_request";
	end
	local szSignature = string.format("kimte:%.0f", nEquipmentId);
	local pEquip = self:FindPlayerEquipmentById(pPlayer, nEquipmentId);
	if (not pEquip) then
		return 0, "kimte_equipment_not_owned";
	end

	local tbEffect = self.tbEffects[szRequestId];
	if (not tbEffect) then
		local nQuote, nAddDur, nResidualId, nResidualPoints = self:QuoteKimTeRepair(pPlayer, pEquip);
		if (not nQuote or nQuote <= 0 or not nAddDur or nAddDur <= 0) then
			return 0, "kimte_equipment_not_damaged";
		end
		if (nResidualId) then
			return 0, string.format("kimte_residual_usable:%.0f:%d",
				nResidualId, nResidualPoints or 0);
		end
		tbEffect = self:EnsureEffect(szRequestId, pPlayer.szName, "REPAIR_KIMTE", szSignature,
			pEquip.nCurDur, pEquip.nMaxDur, nQuote, 0);
	else
		local szEffectError;
		tbEffect, szEffectError = self:EnsureEffect(szRequestId, pPlayer.szName,
			"REPAIR_KIMTE", szSignature, 0, 0, 0, 0);
		if (not tbEffect) then
			return 0, szEffectError;
		end
	end
	if (not tbEffect) then
		return 0, "kimte_effect_unavailable";
	end
	if (pEquip.nCurDur ~= tbEffect.nBeforeA or pEquip.nMaxDur ~= tbEffect.nTargetA) then
		return 1, string.format("kimte_equipment_changed_no_grant:%d:%d",
			pEquip.nCurDur, pEquip.nMaxDur);
	end
	if (tbEffect.nTargetB > 0) then
		return 1, "kimte_already_provisioned";
	elseif (tbEffect.nTargetB < 0) then
		return 0, "kimte_provision_state_uncertain";
	end

	local nQuote, nAddDur, nResidualId, nResidualPoints = self:QuoteKimTeRepair(pPlayer, pEquip);
	if (not nQuote or nQuote <= 0 or not nAddDur or nAddDur <= 0 or nQuote ~= tbEffect.nBeforeB) then
		return 0, "kimte_quote_changed";
	end
	if (nResidualId) then
		return 0, string.format("kimte_residual_usable:%.0f:%d",
			nResidualId, nResidualPoints or 0);
	end
	local nLevel = self.nKimTeLevel;
	if (nQuote > self.nKimTeCapacity) then
		return 0, "kimte_quote_exceeds_level3_capacity";
	end
	if (self:CanAdd(pPlayer, 18, 1, 2, nLevel, 1, 1) ~= 1) then
		return 0, "kimte_bag_full";
	end

	-- Persist authorization first. A retry never adds again from an uncertain state.
	if (self:UpdateRepairEffect(szRequestId, tbEffect, -1) ~= 1) then
		return 0, "kimte_authorization_write_failed";
	end
	local pKimTe = pPlayer.AddItem(18, 1, 2, nLevel);
	if (not pKimTe) then
		return 0, "kimte_add_failed";
	end
	pKimTe.Bind(1);
	pKimTe.SetGenInfo(1, nQuote);
	pKimTe.Sync();
	if (self:UpdateRepairEffect(szRequestId, tbEffect, 1) ~= 1) then
		return 0, "kimte_provision_receipt_failed", 1;
	end
	return 1, string.format("equipment=%.0f 18/1/2/%d points=%d item=%.0f",
		nEquipmentId, nLevel, nQuote, pKimTe.dwId), 1;
end

function tb:ProcessCraftRecycle(pPlayer, tbRow, szRequestId)
	local szItemIds = tostring(tbRow[5] or "");
	local tbIds = self:ParseCraftRecycleIds(szItemIds);
	if (not tbIds) then
		return 0, "invalid_craft_recycle_request";
	end
	local tbEffect = self.tbEffects[szRequestId];
	local tbMeta;
	if (not tbEffect) then
		local tbItems = {};
		local nTotalMakeCost = 0;
		for _, nItemId in ipairs(tbIds) do
			local pItem, nRoom = self:FindPlayerItemByIdAnyRoom(pPlayer, nItemId);
			if (not pItem) then
				return 0, "craft_recycle_item_not_owned";
			end
			local tbItem, szItemError = self:ValidateCraftRecycleItem(pPlayer, pItem, nRoom);
			if (not tbItem) then
				return 0, szItemError;
			end
			tbItems[#tbItems + 1] = tbItem;
			nTotalMakeCost = nTotalMakeCost + tbItem.nMakeCost;
		end
		local nAward = math.floor(nTotalMakeCost / self.nCraftRecycleRate);
		if (nAward < 1) then
			return 0, "craft_recycle_award_zero";
		end
		local nBeforeSoul = pPlayer.GetItemCountInBags(18, 1, 205, 1, -1, 0);
		local szSignature = self:BuildCraftRecycleSignature(tbItems, nAward);
		tbEffect = self:EnsureEffect(szRequestId, pPlayer.szName,
			"RECYCLE_CRAFT_ITEMS", szSignature, #tbItems, 0,
			nBeforeSoul, nBeforeSoul + nAward);
		if (not tbEffect) then
			return 0, "craft_recycle_effect_unavailable";
		end
		tbMeta = self:ParseCraftRecycleSignature(szSignature);
	else
		if (tbEffect.szRole ~= pPlayer.szName or
			tbEffect.szOperation ~= "RECYCLE_CRAFT_ITEMS") then
			return 0, "craft_recycle_effect_mismatch";
		end
		tbMeta = self:ParseCraftRecycleSignature(tbEffect.szSignature);
		if (not tbMeta or tbMeta.szItemIds ~= szItemIds) then
			return 0, "craft_recycle_effect_signature_invalid";
		end
	end
	if (not tbMeta) then
		return 0, "craft_recycle_effect_signature_invalid";
	end
	local nPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
	if (nPhase >= self.EFFECT_PHASE_DONE) then
		return 1, string.format("items=%d make_cost=%d award=%d already_applied=1",
			#tbMeta.tbItems, tbMeta.nTotalMakeCost, tbMeta.nAward), 1;
	end
	local nCurrentSoul = pPlayer.GetItemCountInBags(18, 1, 205, 1, -1, 0);
	if (nCurrentSoul < tbEffect.nBeforeB or nCurrentSoul > tbEffect.nTargetB) then
		return 0, string.format("craft_recycle_soul_state_conflict:%d:%d:%d",
			nCurrentSoul, tbEffect.nBeforeB, tbEffect.nTargetB), 1,
			nPhase >= self.EFFECT_PHASE_MUTATION_INTENT and 1 or 0;
	end
	local nWork = 0;
	if (nPhase < self.EFFECT_PHASE_INPUT_APPLIED) then
		if (nPhase < self.EFFECT_PHASE_MUTATION_INTENT) then
			for _, tbItem in ipairs(tbMeta.tbItems) do
				local pItem, nRoom = self:FindPlayerItemByIdAnyRoom(pPlayer, tbItem.nId);
				if (not pItem or self:IsCraftRecycleSnapshot(pPlayer, pItem, nRoom, tbItem) ~= 1) then
					return 0, "craft_recycle_input_state_conflict";
				end
			end
			if (self:UpdateEffectPhase(szRequestId, tbEffect,
				self.EFFECT_PHASE_MUTATION_INTENT) ~= 1) then
				return 0, "craft_recycle_consume_intent_write_failed", 1, 1;
			end
			nPhase = self.EFFECT_PHASE_MUTATION_INTENT;
		end
		for _, tbItem in ipairs(tbMeta.tbItems) do
			local pItem, nRoom = self:FindPlayerItemByIdAnyRoom(pPlayer, tbItem.nId);
			if (pItem) then
				if (self:IsBagRoom(nRoom) ~= 1) then
					return 0, "craft_recycle_item_moved", math.max(1, nWork), 1;
				end
				if (nWork >= self.nMaxCraftRecycleDeletesPerPoll) then
					return 0, "craft_recycle_input_pending", math.max(1, nWork), 1;
				end
				if (self:IsCraftRecycleSnapshot(pPlayer, pItem, nRoom, tbItem) ~= 1) then
					return 0, "craft_recycle_item_snapshot_changed", math.max(1, nWork), 1;
				end
				if (pPlayer.DelItem(pItem, Player.emKLOSEITEM_CHANGE_HUN) ~= 1) then
					return 0, "craft_recycle_item_delete_pending", math.max(1, nWork), 1;
				end
				nWork = nWork + 1;
			end
		end
		for _, tbItem in ipairs(tbMeta.tbItems) do
			local pItem, nRoom = self:FindPlayerItemByIdAnyRoom(pPlayer, tbItem.nId);
			if (pItem) then
				return 0, self:IsBagRoom(nRoom) == 1 and
					"craft_recycle_input_pending" or "craft_recycle_item_moved",
					math.max(1, nWork), 1;
			end
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect,
			self.EFFECT_PHASE_INPUT_APPLIED) ~= 1) then
			return 0, "craft_recycle_consume_receipt_pending", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_INPUT_APPLIED;
	end
	nCurrentSoul = pPlayer.GetItemCountInBags(18, 1, 205, 1, -1, 0);
	if (nCurrentSoul < tbEffect.nBeforeB or nCurrentSoul > tbEffect.nTargetB) then
		return 0, "craft_recycle_soul_state_conflict_after_delete", math.max(1, nWork), 1;
	end
	if (nCurrentSoul < tbEffect.nTargetB) then
		if (pPlayer.CalcFreeItemCountInBags(18, 1, 205, 1, 0, 0) <
			tbEffect.nTargetB - nCurrentSoul) then
			return 0, "craft_recycle_soulstone_bag_full", math.max(1, nWork), 1;
		end
		if (nPhase < self.EFFECT_PHASE_OUTPUT_INTENT and
			self:UpdateEffectPhase(szRequestId, tbEffect,
				self.EFFECT_PHASE_OUTPUT_INTENT) ~= 1) then
			return 0, "craft_recycle_output_intent_write_failed", math.max(1, nWork), 1;
		end
		local nMissing = tbEffect.nTargetB - nCurrentSoul;
		pPlayer.AddStackItem(18, 1, 205, 1, nil, nMissing);
		nWork = nWork + 1;
		nCurrentSoul = pPlayer.GetItemCountInBags(18, 1, 205, 1, -1, 0);
		if (nCurrentSoul > tbEffect.nTargetB) then
			return 0, "craft_recycle_soulstone_overcredited", math.max(1, nWork), 1;
		elseif (nCurrentSoul < tbEffect.nTargetB) then
			return 0, "craft_recycle_output_pending", math.max(1, nWork), 1;
		end
	end
	if (self:UpdateEffectPhase(szRequestId, tbEffect,
		self.EFFECT_PHASE_OUTPUT_APPLIED) ~= 1) then
		return 0, "craft_recycle_output_receipt_pending", math.max(1, nWork), 1;
	end
	if (self:UpdateEffectPhase(szRequestId, tbEffect,
		self.EFFECT_PHASE_DONE) ~= 1) then
		return 0, "craft_recycle_done_receipt_pending", math.max(1, nWork), 1;
	end
	return 1, string.format("items=%d make_cost=%d award=%d source=craft",
		#tbMeta.tbItems, tbMeta.nTotalMakeCost, tbMeta.nAward), math.max(1, nWork);
end

function tb:ProcessEnhanceEquipmentDirect(pPlayer, tbRow, szRequestId)
	local nEquipmentId = tonumber(tbRow[5]);
	local nFromEnhance = tonumber(tbRow[6]);
	local nTargetEnhance = tonumber(tbRow[7]);
	local szCrystalIds = tostring(tbRow[8] or "");
	local tbRequestIds = self:ParseEnhanceCrystalIds(szCrystalIds);
	if (not nEquipmentId or nEquipmentId <= 0 or nEquipmentId > 4294967295 or
		nEquipmentId ~= math.floor(nEquipmentId) or not nFromEnhance or
		nFromEnhance ~= math.floor(nFromEnhance) or not nTargetEnhance or
		nTargetEnhance ~= math.floor(nTargetEnhance) or nTargetEnhance < 1 or
		nTargetEnhance > 12 or nTargetEnhance ~= nFromEnhance + 1 or not tbRequestIds) then
		return 0, "invalid_enhance_equipment_request";
	end
	local tbHelper = SpecialEvent.RutCuongHoa;
	if (not tbHelper or not tbHelper.RegenerateTransferTarget or
		not tbHelper.IsSupportedEquipGenre or not tbHelper.CanApplyTransferLevel) then
		return 0, "enhance_equipment_helper_unavailable";
	end

	local tbEffect = self.tbEffects[szRequestId];
	local tbMeta;
	if (not tbEffect) then
		local pEquip, nEquipRoom = self:FindPlayerEquipmentById(pPlayer, nEquipmentId);
		if (not pEquip or nEquipRoom ~= Item.ROOM_EQUIP or pEquip.IsEquip() ~= 1 or
			pEquip.nEnhTimes ~= nFromEnhance) then
			return 0, "enhance_equipment_not_equipped_or_level_changed";
		end
		local tbCounts, nExpectedCount = self:GetEnhanceCanonicalCounts(
			pEquip.nDetail, nTargetEnhance);
		if (not tbCounts or nExpectedCount ~= #tbRequestIds) then
			return 0, "enhance_matrix_mismatch";
		end
		if (not tbHelper.IsSupportedEquipGenre or
			tbHelper:IsSupportedEquipGenre(pEquip.nGenre) ~= true) then
			return 0, "enhance_equipment_genre_blocked";
		end
		local nMaximum = Item:CalcMaxEnhanceTimes(pEquip);
		if (not nMaximum or nMaximum < nTargetEnhance) then
			return 0, "enhance_equipment_max_level_too_low";
		end
		if (nTargetEnhance == 12) then
			local bEligible, szEligibilityError = tbHelper:CanApplyTransferLevel(
				pEquip, nTargetEnhance);
			if (bEligible ~= 1) then
				return 0, szEligibilityError or "enhance_equipment_target_ineligible";
			end
		end

		local tbCrystals = {};
		local tbActualCounts = {};
		local nForceBind = 0;
		for _, nCrystalId in ipairs(tbRequestIds) do
			local pCrystal, nCrystalRoom = self:FindPlayerItemByIdAnyRoom(pPlayer, nCrystalId);
			local nCount = pCrystal and (tonumber(pCrystal.nCount) or 1) or 0;
			local nBind = pCrystal and pCrystal.IsBind() or 0;
			local nParticular = nBind == 1 and 114 or 1;
			if (not pCrystal or self:IsBagRoom(nCrystalRoom) ~= 1 or nCount ~= 1 or
				pCrystal.nGenre ~= 18 or pCrystal.nDetail ~= 1 or
				pCrystal.nParticular ~= nParticular or pCrystal.nLevel < 1 or pCrystal.nLevel > 12) then
				return 0, "enhance_crystal_invalid_or_not_singleton";
			end
			tbCrystals[#tbCrystals + 1] = {
				nId = nCrystalId, nLevel = pCrystal.nLevel, nBind = nBind,
			};
			tbActualCounts[pCrystal.nLevel] = (tbActualCounts[pCrystal.nLevel] or 0) + 1;
			if (nBind == 1) then
				nForceBind = 1;
			end
		end
		for nLevel = 1, 12 do
			if ((tbActualCounts[nLevel] or 0) ~= (tbCounts[nLevel] or 0)) then
				return 0, "enhance_matrix_mismatch";
			end
		end
		local szSignature = self:BuildEnhanceEquipmentSignature(nEquipmentId,
			nFromEnhance, nTargetEnhance, pEquip, tbCrystals, nForceBind);
		tbEffect = self:EnsureEffect(szRequestId, pPlayer.szName,
			"ENHANCE_EQUIPMENT_DIRECT", szSignature, nEquipmentId, nTargetEnhance,
			nFromEnhance, #tbCrystals);
		if (not tbEffect) then
			return 0, "enhance_equipment_effect_write_failed";
		end
		tbMeta = self:ParseEnhanceEquipmentSignature(szSignature);
	else
		if (tbEffect.szRole ~= pPlayer.szName or
			tbEffect.szOperation ~= "ENHANCE_EQUIPMENT_DIRECT" or
			tbEffect.nBeforeA ~= nEquipmentId or tbEffect.nTargetA ~= nTargetEnhance or
			tbEffect.nBeforeB ~= nFromEnhance or tbEffect.nTargetB ~= #tbRequestIds) then
			return 0, "enhance_equipment_effect_mismatch";
		end
		tbMeta = self:ParseEnhanceEquipmentSignature(tbEffect.szSignature);
	end
	if (not tbMeta or tbMeta.nEquipmentId ~= nEquipmentId or
		tbMeta.nFromEnhance ~= nFromEnhance or tbMeta.nTargetEnhance ~= nTargetEnhance or
		tbMeta.szCrystalIds ~= self:CanonicalEnhanceCrystalIds(tbRequestIds) or
		#tbMeta.tbCrystals ~= tbEffect.nTargetB) then
		return 0, "enhance_equipment_effect_invalid";
	end

	local nPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
	if (nPhase >= self.EFFECT_PHASE_DONE) then
		return 1, string.format("equipment=%.0f from=%d target=%d crystals=%d already_applied=1",
			nEquipmentId, nFromEnhance, nTargetEnhance, #tbMeta.tbCrystals), 1;
	end
	local nWork = 0;
	if (nPhase == self.EFFECT_PHASE_AUTHORIZED) then
		local pEquip, szSnapshotError = self:ValidateEnhanceEquipmentSnapshot(pPlayer, tbMeta);
		if (not pEquip) then
			return 0, szSnapshotError or "enhance_state_changed_before_intent";
		end
		local nMaximum = Item:CalcMaxEnhanceTimes(pEquip);
		if (not nMaximum or nMaximum < nTargetEnhance) then
			return 0, "enhance_equipment_max_level_changed";
		end
		if (nTargetEnhance == 12) then
			local bEligible, szEligibilityError = tbHelper:CanApplyTransferLevel(
				pEquip, nTargetEnhance);
			if (bEligible ~= 1) then
				return 0, szEligibilityError or "enhance_equipment_target_ineligible";
			end
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect,
			self.EFFECT_PHASE_MUTATION_INTENT) ~= 1) then
			return 0, "enhance_consume_intent_write_failed";
		end
		nPhase = self.EFFECT_PHASE_MUTATION_INTENT;
	end

	if (nPhase < self.EFFECT_PHASE_INPUT_APPLIED) then
		local pEquip, nEquipRoom = self:FindPlayerEquipmentById(pPlayer, nEquipmentId);
		if (not self:IsEnhanceEquipmentBefore(pEquip, nEquipRoom, tbMeta)) then
			return 0, "enhance_equipment_changed_after_intent", math.max(1, nWork), 1;
		end
		for _, tbCrystal in ipairs(tbMeta.tbCrystals) do
			local pCrystal, nCrystalRoom = self:FindPlayerItemByIdAnyRoom(
				pPlayer, tbCrystal.nId);
			if (pCrystal) then
				if (not self:IsEnhanceCrystalSnapshot(pCrystal, nCrystalRoom, tbCrystal, 1)) then
					return 0, "enhance_crystal_moved_or_changed_after_intent",
						math.max(1, nWork), 1;
				end
				if (pPlayer.DelItem(pCrystal) ~= 1 and
					self:FindPlayerItemByIdAnyRoom(pPlayer, tbCrystal.nId)) then
					return 0, "enhance_crystal_delete_pending", math.max(1, nWork), 1;
				end
				nWork = nWork + 1;
			end
			if (self:FindPlayerItemByIdAnyRoom(pPlayer, tbCrystal.nId)) then
				return 0, "enhance_crystal_still_present", math.max(1, nWork), 1;
			end
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect,
			self.EFFECT_PHASE_INPUT_APPLIED) ~= 1) then
			return 0, "enhance_input_receipt_pending", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_INPUT_APPLIED;
	end

	local pEquip, nEquipRoom = self:FindPlayerEquipmentById(pPlayer, nEquipmentId);
	if (not self:IsEnhanceEquipmentIdentity(pEquip, nEquipRoom, tbMeta) or
		(pEquip.nEnhTimes ~= nFromEnhance and pEquip.nEnhTimes ~= nTargetEnhance)) then
		return 0, "enhance_equipment_conflict_after_consume", math.max(1, nWork), 1;
	end
	if (nPhase < self.EFFECT_PHASE_OUTPUT_INTENT) then
		if (pEquip.nEnhTimes == nFromEnhance and pEquip.IsBind() ~= tbMeta.nEquipBind) then
			return 0, "enhance_equipment_bind_changed_before_regenerate",
				math.max(1, nWork), 1;
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect,
			self.EFFECT_PHASE_OUTPUT_INTENT) ~= 1) then
			return 0, "enhance_output_intent_write_failed", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_OUTPUT_INTENT;
	end
	if (nPhase < self.EFFECT_PHASE_OUTPUT_APPLIED) then
		if (not self:IsEnhanceEquipmentApplied(pEquip, nEquipRoom, tbMeta)) then
			if (pEquip.nEnhTimes ~= nFromEnhance and pEquip.nEnhTimes ~= nTargetEnhance) then
				return 0, "enhance_equipment_level_conflict", math.max(1, nWork), 1;
			end
			local nExpectedBind = tbMeta.nForceBind == 1 and 1 or tbMeta.nEquipBind;
			if (pEquip.nEnhTimes == nFromEnhance and pEquip.IsBind() ~= tbMeta.nEquipBind) then
				return 0, "enhance_equipment_bind_conflict", math.max(1, nWork), 1;
			elseif (pEquip.nEnhTimes == nTargetEnhance and
				pEquip.IsBind() ~= nExpectedBind and
				(not (tbMeta.nForceBind == 1 and pEquip.IsBind() == 0))) then
				return 0, "enhance_equipment_applied_bind_conflict", math.max(1, nWork), 1;
			end
			Setting:SetGlobalObj(pPlayer);
			local bApplied, szApplyError = tbHelper:RegenerateTransferTarget(
				pEquip, nTargetEnhance, tbMeta.nForceBind);
			Setting:RestoreGlobalObj();
			if (bApplied ~= 1) then
				return 0, szApplyError or "enhance_regenerate_pending", math.max(1, nWork), 1;
			end
			nWork = nWork + 1;
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect,
			self.EFFECT_PHASE_OUTPUT_APPLIED) ~= 1) then
			return 0, "enhance_output_receipt_pending", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_OUTPUT_APPLIED;
	end

	pEquip, nEquipRoom = self:FindPlayerEquipmentById(pPlayer, nEquipmentId);
	if (not self:IsEnhanceEquipmentApplied(pEquip, nEquipRoom, tbMeta)) then
		return 0, "enhance_equipment_not_applied", math.max(1, nWork), 1;
	end
	for _, tbCrystal in ipairs(tbMeta.tbCrystals) do
		if (self:FindPlayerItemByIdAnyRoom(pPlayer, tbCrystal.nId)) then
			return 0, "enhance_consumed_crystal_reappeared", math.max(1, nWork), 1;
		end
	end
	if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_DONE) ~= 1) then
		return 0, "enhance_done_receipt_pending", math.max(1, nWork), 1;
	end
	return 1, string.format("equipment=%.0f from=%d target=%d crystals=%d force_bind=%d",
		nEquipmentId, nFromEnhance, nTargetEnhance, #tbMeta.tbCrystals,
		tbMeta.nForceBind), math.max(1, nWork);
end

function tb:ProcessEnhanceTransferDirect(pPlayer, tbRow, szRequestId)
	local nOldId = tonumber(tbRow[5]);
	local nNewId = tonumber(tbRow[6]);
	local nExpectedEnhance = tonumber(tbRow[7]);
	if (not nOldId or nOldId <= 0 or nOldId > 4294967295 or
		nOldId ~= math.floor(nOldId) or not nNewId or nNewId <= 0 or
		nNewId > 4294967295 or nNewId ~= math.floor(nNewId) or nOldId == nNewId or
		not nExpectedEnhance or nExpectedEnhance ~= math.floor(nExpectedEnhance) or
		nExpectedEnhance < 1 or nExpectedEnhance > 16) then
		return 0, "invalid_enhance_transfer_request";
	end
	local tbHelper = SpecialEvent.RutCuongHoa;
	if (not tbHelper or not tbHelper.ValidateBotDirectTransfer or
		not tbHelper.RegenerateTransferTarget) then
		return 0, "enhance_transfer_helper_unavailable";
	end

	local tbEffect = self.tbEffects[szRequestId];
	local tbMeta;
	if (not tbEffect) then
		local pOld, nOldRoom = self:FindPlayerEquipmentById(pPlayer, nOldId);
		local pNew, nNewRoom = self:FindPlayerEquipmentById(pPlayer, nNewId);
		if (not pOld or not pNew) then
			return 0, "enhance_transfer_item_not_owned";
		end
		if (self:IsBagRoom(nOldRoom) ~= 1 or nNewRoom ~= Item.ROOM_EQUIP) then
			return 0, "enhance_transfer_item_room_mismatch";
		end
		Setting:SetGlobalObj(pPlayer);
		local tbContext, szValidateError = tbHelper:ValidateBotDirectTransfer(
			pPlayer, pOld, pNew, nExpectedEnhance);
		Setting:RestoreGlobalObj();
		if (not tbContext) then
			return 0, szValidateError or "enhance_transfer_validation_failed";
		end
		local szSignature = self:BuildTransferSignature(nOldId, nNewId,
			nExpectedEnhance, tbContext, pOld, pNew);
		tbEffect = self:EnsureEffect(szRequestId, pPlayer.szName, "ENHANCE_TRANSFER_DIRECT",
			szSignature, nOldId, nNewId, nExpectedEnhance, tbContext.nNewEnhanceBefore);
		if (not tbEffect) then
			return 0, "enhance_transfer_effect_write_failed";
		end
		tbMeta = self:ParseTransferSignature(szSignature);
	else
		if (tbEffect.szRole ~= pPlayer.szName or tbEffect.szOperation ~= "ENHANCE_TRANSFER_DIRECT" or
			tbEffect.nBeforeA ~= nOldId or tbEffect.nTargetA ~= nNewId or
			tbEffect.nBeforeB ~= nExpectedEnhance) then
			return 0, "enhance_transfer_effect_mismatch";
		end
		tbMeta = self:ParseTransferSignature(tbEffect.szSignature);
	end
	if (not tbMeta or tbMeta.nOldId ~= nOldId or tbMeta.nNewId ~= nNewId or
		tbMeta.nExpectedEnhance ~= nExpectedEnhance or
		tbMeta.nNewEnhanceBefore ~= tbEffect.nTargetB) then
		return 0, "enhance_transfer_effect_invalid";
	end

	local nPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
	if (nPhase >= self.EFFECT_PHASE_DONE) then
		return 1, string.format("old=%.0f new=%.0f enhance=%d already_applied=1",
			nOldId, nNewId, nExpectedEnhance), 1;
	end

	local nWork = 0;
	local pNew, nNewRoom = self:FindPlayerEquipmentById(pPlayer, nNewId);
	if (not self:IsTransferTargetIdentity(pNew, nNewRoom, tbMeta)) then
		return 0, "enhance_transfer_target_changed", 1, nPhase >= self.EFFECT_PHASE_MUTATION_INTENT and 1 or 0;
	end

	if (nPhase == self.EFFECT_PHASE_AUTHORIZED) then
		local pOld, nOldRoom = self:FindPlayerEquipmentById(pPlayer, nOldId);
		if (not pOld) then
			return 0, "enhance_transfer_old_missing_before_intent";
		end
		if (self:IsBagRoom(nOldRoom) ~= 1 or not self:IsTransferTargetBefore(
			pNew, nNewRoom, tbMeta)) then
			return 0, "enhance_transfer_room_or_target_changed_before_intent";
		end
		Setting:SetGlobalObj(pPlayer);
		local tbContext, szValidateError = tbHelper:ValidateBotDirectTransfer(
			pPlayer, pOld, pNew, nExpectedEnhance);
		Setting:RestoreGlobalObj();
		if (not tbContext or self:BuildTransferSignature(nOldId, nNewId,
			nExpectedEnhance, tbContext, pOld, pNew) ~= tbEffect.szSignature) then
			return 0, szValidateError or "enhance_transfer_state_changed_before_intent";
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_MUTATION_INTENT) ~= 1) then
			return 0, "enhance_transfer_intent_write_failed";
		end
		nPhase = self.EFFECT_PHASE_MUTATION_INTENT;
	end

	if (nPhase < self.EFFECT_PHASE_INPUT_APPLIED) then
		local pOld, nOldRoom = self:FindPlayerEquipmentById(pPlayer, nOldId);
		if (pOld) then
			if (not self:IsTransferSourceSnapshot(pOld, nOldRoom, tbMeta)) then
				return 0, "enhance_transfer_old_changed_after_intent", 1, 1;
			end
			if (pPlayer.DelItem(pOld) ~= 1 and self:FindPlayerEquipmentById(pPlayer, nOldId)) then
				return 0, "enhance_transfer_old_delete_pending", 1, 1;
			end
			nWork = nWork + 1;
		end
		if (self:FindPlayerEquipmentById(pPlayer, nOldId)) then
			return 0, "enhance_transfer_old_still_present", math.max(1, nWork), 1;
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_INPUT_APPLIED) ~= 1) then
			return 0, "enhance_transfer_old_receipt_pending", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_INPUT_APPLIED;
	end

	pNew, nNewRoom = self:FindPlayerEquipmentById(pPlayer, nNewId);
	if (not self:IsTransferTargetIdentity(pNew, nNewRoom, tbMeta)) then
		return 0, "enhance_transfer_target_missing_after_old_deleted", math.max(1, nWork), 1;
	end
	if (nPhase < self.EFFECT_PHASE_OUTPUT_INTENT) then
		if (not self:IsTransferTargetBefore(pNew, nNewRoom, tbMeta)) then
			return 0, "enhance_transfer_target_changed_before_regenerate", math.max(1, nWork), 1;
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_OUTPUT_INTENT) ~= 1) then
			return 0, "enhance_transfer_regenerate_intent_write_failed", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_OUTPUT_INTENT;
	end
	if (nPhase < self.EFFECT_PHASE_OUTPUT_APPLIED) then
		if (pNew.nEnhTimes ~= tbMeta.nNewEnhanceBefore and pNew.nEnhTimes ~= nExpectedEnhance) then
			return 0, "enhance_transfer_target_enhance_conflict", math.max(1, nWork), 1;
		end
		if (pNew.nEnhTimes == tbMeta.nNewEnhanceBefore and
			pNew.IsBind() ~= tbMeta.nNewBindBefore) then
			return 0, "enhance_transfer_target_bind_conflict", math.max(1, nWork), 1;
		end
		Setting:SetGlobalObj(pPlayer);
		local bApplied, szApplyError = tbHelper:RegenerateTransferTarget(
			pNew, nExpectedEnhance, tbMeta.nForceBind);
		Setting:RestoreGlobalObj();
		if (bApplied ~= 1) then
			return 0, szApplyError or "enhance_transfer_regenerate_pending", math.max(1, nWork), 1;
		end
		-- Regenerate mutates the server-side item object but does not emit the
		-- item sync packet. Push the new enhancement/bind state to the client.
		pNew.Sync();
		nWork = nWork + 1;
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_OUTPUT_APPLIED) ~= 1) then
			return 0, "enhance_transfer_regenerate_receipt_pending", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_OUTPUT_APPLIED;
	end
	if (not self:IsTransferTargetApplied(pNew, nNewRoom, tbMeta)) then
		return 0, "enhance_transfer_target_not_applied", math.max(1, nWork), 1;
	end

	if (tbMeta.bHighTransfer == 1 and nPhase < self.EFFECT_PHASE_QUOTA_APPLIED) then
		local nCurrentQuota = pPlayer.GetTask(tbMeta.nQuotaTask, 1);
		if (nCurrentQuota == tbMeta.nQuotaBefore) then
			pPlayer.SetTask(tbMeta.nQuotaTask, 1, tbMeta.nQuotaBefore + 1);
			nCurrentQuota = pPlayer.GetTask(tbMeta.nQuotaTask, 1);
			nWork = nWork + 1;
		end
		if (nCurrentQuota ~= tbMeta.nQuotaBefore + 1) then
			return 0, "enhance_transfer_quota_state_conflict", math.max(1, nWork), 1;
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_QUOTA_APPLIED) ~= 1) then
			return 0, "enhance_transfer_quota_receipt_pending", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_QUOTA_APPLIED;
	end

	if (tbMeta.bHighTransfer == 1) then
		if (tbHelper:AppendTransferHistoryOnce(szRequestId, pPlayer, pNew,
			nExpectedEnhance, tbMeta.nQuotaBefore) ~= 1) then
			return 0, "enhance_transfer_history_pending", math.max(1, nWork), 1;
		end
	end
	if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_DONE) ~= 1) then
		return 0, "enhance_transfer_done_receipt_pending", math.max(1, nWork), 1;
	end
	return 1, string.format("old=%.0f new=%.0f enhance=%d high=%d quota_task=%d quota_before=%d",
		nOldId, nNewId, nExpectedEnhance, tbMeta.bHighTransfer,
		tbMeta.nQuotaTask, tbMeta.nQuotaBefore), math.max(1, nWork);
end

function tb:ProcessCrystalExchange(pPlayer, tbRow, szRequestId)
	local nFrom = tonumber(tbRow[5]);
	local nTo = tonumber(tbRow[6]);
	local nBind = tonumber(tbRow[7]);
	local nBatches = tonumber(tbRow[8]);
	local nSourceId = 0;
	if (#tbRow >= 10) then
		nSourceId = tonumber(tbRow[9]);
	end
	if (not nFrom or not nTo or nFrom < 1 or nFrom > 12 or nTo < 1 or nTo > 12 or
		math.abs(nFrom - nTo) ~= 1 or (nBind ~= 0 and nBind ~= 1) or not nBatches or
		nFrom ~= math.floor(nFrom) or nTo ~= math.floor(nTo) or
		nBatches ~= math.floor(nBatches) or nBatches < 1 or
		nBatches > self.nMaxExchangeBatches or not nSourceId or nSourceId < 0 or
		nSourceId ~= math.floor(nSourceId)) then
		return 0, "invalid_exchange_request";
	end
	local nInput = nBatches;
	local nOutput = nBatches * 3;
	if (nTo > nFrom) then
		nInput = nBatches * 3;
		 nOutput = nBatches;
	end
	local nParticular = nBind == 1 and 114 or 1;
	local szSignature = string.format("exchange:%d:%d:%d:%d", nFrom, nTo, nBind, nBatches);
	if (nSourceId > 0) then
		szSignature = string.format("exchange:%d:%d:%d:%d:%.0f",
			nFrom, nTo, nBind, nBatches, nSourceId);
	end
	local tbEffect = self.tbEffects[szRequestId];
	if (not tbEffect) then
		local nHaveFrom = pPlayer.GetItemCountInBags(18, 1, nParticular, nFrom, -1, nBind);
		if (nHaveFrom < nInput) then
			return 0, string.format("exchange_input_missing:%d:%d", nHaveFrom, nInput);
		end
		if (nSourceId > 0) then
			local pSource = self:FindPlayerBagItemById(pPlayer, nSourceId);
			if (not pSource or pSource.nGenre ~= 18 or pSource.nDetail ~= 1 or
				pSource.nParticular ~= nParticular or pSource.nLevel ~= nFrom or
				pSource.IsBind() ~= nBind or (tonumber(pSource.nCount) or 1) < nInput) then
				return 0, "exchange_source_invalid";
			end
		end
		local nHaveTo = pPlayer.GetItemCountInBags(18, 1, nParticular, nTo, -1, nBind);
		tbEffect = self:EnsureEffect(szRequestId, pPlayer.szName, "CRYSTAL_EXCHANGE",
			szSignature, nHaveFrom, nHaveFrom - nInput, nHaveTo, nHaveTo + nOutput);
	else
		local szEffectError;
		tbEffect, szEffectError = self:EnsureEffect(szRequestId, pPlayer.szName,
			"CRYSTAL_EXCHANGE", szSignature, 0, 0, 0, 0);
		if (not tbEffect) then
			return 0, szEffectError;
		end
	end
	if (not tbEffect) then
		return 0, "exchange_effect_unavailable";
	end
	local nEffectPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
	if (nEffectPhase >= self.EFFECT_PHASE_DONE) then
		return 1, string.format("from=%d to=%d bind=%d already_applied=1",
			nFrom, nTo, nBind), 1;
	end

	local nCurrentFrom = pPlayer.GetItemCountInBags(18, 1, nParticular, nFrom, -1, nBind);
	local nCurrentTo = pPlayer.GetItemCountInBags(18, 1, nParticular, nTo, -1, nBind);
	if (nCurrentFrom < tbEffect.nTargetA or nCurrentFrom > tbEffect.nBeforeA) then
		return 0, string.format("exchange_input_state_conflict:%d:%d:%d",
			nCurrentFrom, tbEffect.nBeforeA, tbEffect.nTargetA), 1,
			nEffectPhase >= self.EFFECT_PHASE_MUTATION_INTENT and 1 or 0;
	end
	if (nCurrentTo < tbEffect.nBeforeB or nCurrentTo > tbEffect.nTargetB) then
		return 0, string.format("exchange_output_state_conflict:%d:%d:%d",
			nCurrentTo, tbEffect.nBeforeB, tbEffect.nTargetB), 1,
			nEffectPhase >= self.EFFECT_PHASE_MUTATION_INTENT and 1 or 0;
	end
	local nWork = 0;
	local nMissingOutput = tbEffect.nTargetB - nCurrentTo;
	if (nCurrentFrom > tbEffect.nTargetA and nMissingOutput > 0 and
		tbEffect.nTargetA ~= 0 and
		self:CanAdd(pPlayer, 18, 1, nParticular, nTo, nBind, nMissingOutput) ~= 1) then
		return 0, "exchange_output_bag_full_before_consume", 1, 1;
	end
	if (nCurrentFrom > tbEffect.nTargetA) then
		if ((tonumber(tbEffect.nPhase) or 0) < self.EFFECT_PHASE_MUTATION_INTENT and
			self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_MUTATION_INTENT) ~= 1) then
			return 0, "exchange_consume_intent_write_failed", 1, 1;
		end
		local nRemainingInput = nCurrentFrom - tbEffect.nTargetA;
		if (nSourceId > 0) then
			local pSource = self:FindPlayerBagItemById(pPlayer, nSourceId);
			local nSourceCount = pSource and (tonumber(pSource.nCount) or 1) or 0;
			if (not pSource or pSource.nGenre ~= 18 or pSource.nDetail ~= 1 or
				pSource.nParticular ~= nParticular or pSource.nLevel ~= nFrom or
				pSource.IsBind() ~= nBind or nSourceCount < nRemainingInput) then
				return 0, "exchange_source_state_conflict", math.max(1, nWork), 1;
			end
			if (nSourceCount == nRemainingInput) then
				if (pPlayer.DelItem(pSource) ~= 1) then
					return 0, "exchange_source_consume_failed", math.max(1, nWork), 1;
				end
			elseif (pSource.SetCount(nSourceCount - nRemainingInput) ~= 1) then
				return 0, "exchange_source_count_failed", math.max(1, nWork), 1;
			end
		else
			pPlayer.ConsumeItemInBags2(nRemainingInput, 18, 1, nParticular, nFrom, -1, nBind);
		end
		local nAfterConsume = pPlayer.GetItemCountInBags(18, 1, nParticular, nFrom, -1, nBind);
		nWork = nWork + math.max(0, nCurrentFrom - nAfterConsume);
		if (nAfterConsume < tbEffect.nTargetA) then
			return 0, "exchange_input_consumed_below_target", math.max(1, nWork), 1;
		elseif (nAfterConsume > tbEffect.nTargetA) then
			return 0, "exchange_input_consume_pending", math.max(1, nWork), 1;
		end
		nCurrentFrom = nAfterConsume;
	end
	if ((tonumber(tbEffect.nPhase) or 0) < self.EFFECT_PHASE_INPUT_APPLIED and
		self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_INPUT_APPLIED) ~= 1) then
		return 0, "exchange_input_receipt_pending", math.max(1, nWork), 1;
	end

	nCurrentTo = pPlayer.GetItemCountInBags(18, 1, nParticular, nTo, -1, nBind);
	if (nCurrentTo < tbEffect.nBeforeB or nCurrentTo > tbEffect.nTargetB) then
		return 0, "exchange_output_changed_after_consume", math.max(1, nWork), 1;
	end
	if (nCurrentTo < tbEffect.nTargetB) then
		if ((tonumber(tbEffect.nPhase) or 0) < self.EFFECT_PHASE_OUTPUT_INTENT and
			self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_OUTPUT_INTENT) ~= 1) then
			return 0, "exchange_output_intent_write_failed", math.max(1, nWork), 1;
		end
		local bAdded, nAdded, szAddError = self:AddItemsToTargetResumable(pPlayer,
			18, 1, nParticular, nTo, nBind, nBind, tbEffect.nTargetB);
		nWork = nWork + math.max(0, nAdded or 0);
		if (bAdded ~= 1) then
			return 0, szAddError or "exchange_output_pending", math.max(1, nWork), 1;
		end
	end
	nCurrentTo = pPlayer.GetItemCountInBags(18, 1, nParticular, nTo, -1, nBind);
	if (nCurrentFrom ~= tbEffect.nTargetA or nCurrentTo ~= tbEffect.nTargetB) then
		return 0, "exchange_final_state_pending", math.max(1, nWork), 1;
	end
	if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_DONE) ~= 1) then
		return 0, "exchange_done_receipt_pending", math.max(1, nWork), 1;
	end
	return 1, string.format("from=%d to=%d bind=%d input=%d output=%d source=%.0f", nFrom, nTo,
		nBind, nInput, nOutput, nSourceId), math.max(1, nWork);
end

if (tb.nTimerId) then
	tb:Start();
end
ServerEvent:RegisterServerStartFunc(tb.Start, tb);
