#!/usr/bin/env python3
"""Generate and validate the 960-account bot catalog."""

from __future__ import annotations

import argparse
import collections
import itertools
import re
import sqlite3
import sys
import unicodedata
from dataclasses import dataclass
from pathlib import Path


DATA_PATH = Path(__file__).with_name("data.txt")
SEED_ACCOUNT_COUNT = 300
TOTAL_ACCOUNTS = 960
TEAM_SIZE = 6
TOTAL_TEAMS = TOTAL_ACCOUNTS // TEAM_SIZE
TOTAL_WORKS = TOTAL_TEAMS // 2
STORY_SIDE_LABELS = ("Chính tuyến", "Đối nghịch")

HEADER = [
    "STT",
    "Nhóm",
    "Thuộc team",
    "Đội trưởng",
    "Vị trí PT",
    "Vai trò PT",
    "Tác phẩm",
    "Phe",
    "Bang hội",
    "Username",
    "Password",
    "Tên nhân vật",
    "Giới tính",
    "Môn phái",
    "Hệ phái",
    "Gia Tộc",
    "Tộc trưởng",
    "Tộc phó",
    "Vai trò Gia Tộc",
    "Vai trò Bang hội",
    "Mô tả đội nhóm",
    "Khu vực thường trú",
]
LEGACY_HEADER = HEADER[:-1]


@dataclass(frozen=True)
class Guild:
    name: str
    side: str
    kins: tuple[str, str, str, str]


@dataclass(frozen=True)
class HomeArea:
    map_id: int
    display_name: str
    server_name: str
    map_type: str

    @property
    def value(self) -> str:
        return f"{self.map_id} - {self.display_name}"


@dataclass(frozen=True)
class StoryParty:
    label: str
    roles: tuple[str, ...]


@dataclass(frozen=True)
class StoryWork:
    title: str
    parties: tuple[StoryParty, StoryParty]


def story_work(title: str, protagonists: str, opponents: str) -> StoryWork:
    return StoryWork(
        title,
        (
            StoryParty(STORY_SIDE_LABELS[0], tuple(protagonists.split())),
            StoryParty(STORY_SIDE_LABELS[1], tuple(opponents.split())),
        ),
    )


# Alternating Tống/Kim also keeps every licensed prefix reasonably balanced.
GUILDS = (
    Guild("ThiênMinh", "Tống", ("ThiênKiếm", "ThanhVân", "TinhHỏa", "BạchHổ")),
    Guild("HắcMinh", "Kim", ("HuyếtẢnh", "MaDiễm", "UMinh", "VôThường")),
    Guild("TrườngVân", "Tống", ("LongVân", "HạoKhí", "PhongLôi", "KiếmTâm")),
    Guild("XíchDiễm", "Kim", ("ViêmLong", "HỏaVũ", "XíchLôi", "LiệtDương")),
    Guild("VânMộng", "Tống", ("NguyệtHoa", "ThủyKính", "MộngĐiệp", "LinhSơn")),
    Guild("BắcMạc", "Kim", ("SươngLang", "HànGiang", "BắcĐẩu", "ThiếtKỵ")),
)

KIN_OFFICES = ("Bang chủ", "Phó bang chủ", "Trưởng lão", "Trưởng lão")

HOME_AREAS = (
    HomeArea(1, "Vân Trung Trấn", "Vân Trung Trấn", "village"),
    HomeArea(2, "Long Môn Trấn", "Long Môn Trấn", "village"),
    HomeArea(3, "Vĩnh Lạc Trấn", "Vĩnh Lạc Trấn", "village"),
    HomeArea(4, "Đạo Hương Thôn", "Đạo Hương Thôn", "village"),
    HomeArea(5, "Giang Tân Thôn", "Giang Tân Thôn", "village"),
    HomeArea(6, "Thạch Cổ Trấn", "Thạch Cổ Trấn", "village"),
    HomeArea(7, "Long Tuyền Thôn", "Long Tuyền Thôn", "village"),
    HomeArea(8, "Ba Lăng Huyện", "Ba Lăng Huyện", "village"),
    HomeArea(23, "Biện Kinh", "Biện Kinh Phủ", "city"),
    HomeArea(24, "Phượng Tường", "Phượng Tường Phủ", "city"),
    HomeArea(25, "Tương Dương", "Tương Dương Phủ", "city"),
    HomeArea(26, "Dương Châu", "Dương Châu Phủ", "city"),
    HomeArea(27, "Thành Đô", "Thành Đô Phủ", "city"),
    HomeArea(28, "Đại Lý", "Đại Lý Phủ", "city"),
    HomeArea(29, "Lâm An", "Lâm An Phủ", "city"),
)

# 44 new prefixes x 15 suffixes = exactly 660 new accounts.
USERNAME_PREFIXES = (
    "aran", "belu", "ciro", "davi", "elon", "firo", "gavi", "helo", "ivar", "juno", "kavi",
    "lexi", "moro", "nilo", "oran", "pavi", "rilo", "senu", "tavi", "ulon", "vari", "xeno",
    "yavi", "zeno", "aeri", "brio", "cyra", "drio", "enzo", "falo", "gria", "hylo", "iora",
    "jexa", "kyro", "lira", "mylo", "nera", "oska", "pyro", "rhea", "sylo", "tyra", "vora",
)
USERNAME_SUFFIXES = (
    "bor", "kel", "nex", "rim", "zen", "mir", "sol", "qin", "tav", "ros", "val", "tor", "lux", "dak", "ven",
)
# Avoid credentials that are substrings of compiled diagnostic strings; the
# release build scans for exact plaintext credentials inside the executable.
USERNAME_RENAMES = {"nerator": "neraqyx"}
PASSWORD_WORDS = (
    "GioThu", "MuaHa", "KeoDau", "BienNho", "NhoXanh", "BanhMi", "LuaHong", "MeVang", "SuaTuoi", "SuongMai",
    "TaoDo", "NangMai", "TrucXanh", "CamNgot", "HoaSen", "ComNon", "ChanhTuoi", "MayXanh", "SaoDem", "DuaMat",
)

SEED_WORK_RENAMES = {
    "Dragon Ball": "Bảy Viên Ngọc Rồng",
    "One Piece": "Hải Tặc Mũ Rơm",
    "Naruto": "Hỏa Ảnh Nhẫn Giả",
    "Bleach": "Tử Thần",
    "Mortal Kombat": "Cuộc Chiến Sinh Tử",
    "Solo Leveling": "Thăng Cấp Một Mình",
    "Fate Stay Night": "Đêm Định Mệnh",
    "God of War": "Chiến Thần",
}

# Remove synthetic suffixes and fix machine-transliterated Vietnamese names.
# Standard foreign proper names remain unchanged.
SEED_ROLE_RENAMES = {
    "BulmaAI": "BulmaBriefs",
    "Bulma": "BulmaBriefs",
    "NappaAI": "GeneralNappa",
    "Nappa": "GeneralNappa",
    "KeflaAI": "KeflaSaiyan",
    "Kefla": "KeflaSaiyan",
    "SonGoku": "NgộKhôngR",
    "LuffyAI": "MonkeyLuffy",
    "Luffy": "MonkeyLuffy",
    "SanjiAI": "VinsmokeSanji",
    "Sanji": "VinsmokeSanji",
    "UsoppAI": "Sogeking",
    "Usopp": "Sogeking",
    "KaidoAI": "KaidoDragon",
    "Kaido": "KaidoDragon",
    "ObitoAI": "ObitoUchiha",
    "Obito": "ObitoUchiha",
    "DanzoAI": "DanzoShimura",
    "Danzo": "DanzoShimura",
    "AizenAI": "SosukeAizen",
    "Aizen": "SosukeAizen",
    "MuzanAI": "MuzanKibutsuji",
    "Muzan": "MuzanKibutsuji",
    "AkazaAI": "AkazaDemon",
    "Akaza": "AkazaDemon",
    "TuMaYi": "TrọngĐạt",
    "TưMãÝ": "TrọngĐạt",
    "AnLanAI": "AnLanVương",
    "OnagaAI": "OnagaDragon",
    "Onaga": "OnagaDragon",
    "BaranAI": "BaranMonarch",
    "Baran": "BaranMonarch",
    "RakanAI": "RakanBeast",
    "Rakan": "RakanBeast",
    "SaberAI": "Artoria",
    "Saber": "Artoria",
    "RiderAI": "MedusaRider",
    "Rider": "MedusaRider",
    "KireiAI": "KireiKotomine",
    "Kirei": "KireiKotomine",
    "DarkSakura": "SakuraHắc",
    "MedeaAI": "MedeaCaster",
    "Medea": "MedeaCaster",
    "FreyaAI": "FreyaValkyrie",
    "Freya": "FreyaValkyrie",
    "MimirAI": "MimirSage",
    "Mimir": "MimirSage",
    "KingZeus": "ThầnZeus",
}

# The first 50 seed parties already cover 25 works. These 55 additional works
# provide exactly one protagonist roster and one opposing roster each.
NEW_WORKS = (
    story_work(
        "The Lord of the Rings",
        "FrodoBaggins Samwise Aragorn Legolas GimliGloin Gandalf",
        "Sauron Saruman Witchking Gothmog Grishnakh Shelob",
    ),
    story_work(
        "Harry Potter",
        "HarryPotter Hermione RonWeasley Dumbledore SiriusBlack SeverusSnape",
        "Voldemort Bellatrix LuciusMalfoy FenrirGreyback PeterPettigrew BartyCrouch",
    ),
    story_work(
        "Star Wars",
        "LukeSkywalker LeiaOrgana HanSolo ObiWanKenobi MasterYoda AhsokaTano",
        "DarthVader Palpatine DarthMaul CountDooku KyloRen GrandTarkin",
    ),
    story_work(
        "Avengers",
        "IronMan CaptainAmerica BlackWidow Hawkeye BruceBanner DoctorStrange",
        "Thanos Ultron LokiLaufeyson RedSkull HelaAsgard KangConqueror",
    ),
    story_work(
        "Justice League",
        "Superman Batman WonderWoman Aquaman BarryAllen GreenLantern",
        "Darkseid LexLuthor Brainiac ReverseFlash Sinestro Cheetah",
    ),
    story_work(
        "Pokemon Kanto",
        "AshKetchum MistyWater BrockStone Pikachu Charizard Bulbasaur",
        "Giovanni Jessie JamesRocket Meowth Mewtwo Gengar",
    ),
    story_work(
        "Digimon Adventure",
        "TaiKamiya MattIshida SoraTakenouchi IzzyIzumi MimiTachikawa JoeKido",
        "Myotismon Devimon Etemon Piedmon Machinedramon Apocalymon",
    ),
    story_work(
        "Fullmetal Alchemist",
        "EdwardElric AlphonseElric WinryRockbell RoyMustang RizaHawkeye MaesHughes",
        "Father KingBradley EnvyHomunculus LustHomunculus Gluttony SolfKimblee",
    ),
    story_work(
        "Hunter x Hunter",
        "GonFreecss KilluaZoldyck Kurapika Leorio BiscuitKrueger KiteHunter",
        "Meruem Chrollo HisokaMorrow IllumiZoldyck Neferpitou Shaiapouf",
    ),
    story_work(
        "Jujutsu Kaisen",
        "YujiItadori Megumi NobaraKugisaki SatoruGojo MakiZenin YutaOkkotsu",
        "RyomenSukuna Kenjaku Mahito JogoCurse HanamiCurse Uraume",
    ),
    story_work(
        "My Hero Academia",
        "IzukuMidoriya KatsukiBakugo ShotoTodoroki OchacoUraraka TenyaIida AllMight",
        "Shigaraki AllForOne DabiVillain HimikoToga Overhaul StainKiller",
    ),
    story_work(
        "Attack on Titan",
        "ErenYeager MikasaAckerman ArminArlert LeviAckerman HangeZoe ErwinSmith",
        "ZekeYeager ReinerBraun Bertholdt AnnieLeonhart YmirFritz RodReiss",
    ),
    story_work(
        "Sword Art Online",
        "Kirito AsunaYuuki KleinSword Lisbeth Silica AgilSword",
        "Heathcliff DeathGun OberonKing Quinella Vassago GabrielMiller",
    ),
    story_work(
        "Fairy Tail",
        "NatsuDragneel LucyHeartfilia GrayFullbuster ErzaScarlet WendyMarvell HappyFairy",
        "ZerefDragneel Acnologia HadesMaster MardGeer IreneBelserion AugustDragneel",
    ),
    story_work(
        "Black Clover",
        "AstaClover SpiritYuno NoelleSilva YamiSukehiro LuckVoltian MagnaSwing",
        "LuciusZogratis DanteZogratis ZenonZogratis VanicaZogratis Zagred Patolli",
    ),
    story_work(
        "Chainsaw Man",
        "DenjiHunter PowerFiend AkiHayakawa Kobeni Himeno Kishibe",
        "Makima KatanaMan RezeBomb SantaClaus DarknessDevil GunDevil",
    ),
    story_work(
        "Tokyo Ghoul",
        "KenKaneki ToukaKirishima HinamiFueguchi NishikiNishio ShuTsukiyama KotaroAmon",
        "KishoArima EtoYoshimura YakumoOomori Tatara NoroGhoul DonatoPorpora",
    ),
    story_work(
        "JoJo Stardust Crusaders",
        "JotaroKujo JosephJoestar NoriakiKakyoin JeanPolnareff MuhammadAvdol IggyStand",
        "DioBrando VanillaIce EnyaGeil HolHorse NdoulStand PetShop",
    ),
    story_work(
        "Saint Seiya",
        "SeiyaPegasus ShiryuDragon HyogaCygnus ShunAndromeda IkkiPhoenix SaoriKido",
        "SagaGemini ShuraCapricorn CamusAquarius Aphrodite Deathmask HadesLord",
    ),
    story_work(
        "InuYasha",
        "Inuyasha Kagome Miroku SangoSlayer Shippo Sesshomaru",
        "Naraku Kagura KannaMirror Hakudoshi ByakuyaWind Magatsuhi",
    ),
    story_work(
        "Yu Yu Hakusho",
        "YusukeUrameshi KazumaKuwabara KuramaFox HieiJaganshi Genkai Koenma",
        "YoungerToguro ElderToguro Sensui Itsuki RandoDemon SuzakuBeast",
    ),
    story_work(
        "Shaman King",
        "YohAsakura AnnaKyoyama Amidamaru MantaOyamada Horohoro RenTao",
        "HaoAsakura LuchistLasso BorisTepes PeyoteDiaz ZangChing AnaholPokki",
    ),
    story_work(
        "Code Geass",
        "Lelouch SuzakuKururugi KallenKozuki Nunnally Jeremiah Rakshata",
        "EmperorCharles Schneizel ViceroyClovis LucianoBradley KnightBismarck Marianne",
    ),
    story_work(
        "Evangelion",
        "ShinjiIkari ReiAyanami AsukaLangley Misato RitsukoAkagi MariMakinami",
        "GendoIkari KozoFuyutsuki KaworuNagisa KeelLorenz ZeruelAngel SachielAngel",
    ),
    story_work(
        "Cowboy Bebop",
        "SpikeSpiegel JetBlack FayeValentine EdwardWong EinCorgi JuliaBebop",
        "Vicious VincentVolaju PierrotFou AsimovSolensan UdaiTaxim MaoYenrai",
    ),
    story_work(
        "Dune",
        "PaulAtreides ChaniKynes LadyJessica DuncanIdaho GurneyHalleck Stilgar",
        "BaronHarkonnen FeydRautha GlossuRabban EmperorShaddam PiterDeVries Mohiam",
    ),
    story_work(
        "The Witcher",
        "GeraltRivia Yennefer CiriFiona TrissMerigold Dandelion ZoltanChivay",
        "EredinKing Imlerith Caranthir Vilgefortz LeoBonhart GaunterOdimm",
    ),
    story_work(
        "Warcraft",
        "Thrall JainaMage AnduinWrynn VarianWrynn Malfurion Tyrande",
        "Guldan ArthasMenethil Illidan Kiljaeden Archimonde Garrosh",
    ),
    story_work(
        "Diablo",
        "Tyrael DeckardCain LeahDiablo Imperius Auriel LorathNahr",
        "Diablo BaalLord Mephisto Malthael Lilith Belial",
    ),
    story_work(
        "StarCraft",
        "JimRaynor SarahKerrigan Artanis Zeratul Tassadar MattHorner",
        "AmonVoid ArcturusMengsk HybridMaar SamirDuran EdmundDuke Overmind",
    ),
    story_work(
        "League of Legends",
        "GarenDemacia Luxanna JarvanDemacia XinZhao PoppyKeeper GalioColossus",
        "Mordekaiser LeBlanc SwainNoxus Darius Draven SionNoxus",
    ),
    story_work(
        "Dota",
        "Davion Mirana Invoker LinaInverse CrystalMaiden Juggernaut",
        "Terrorblade ShadowFiend DoomBringer QueenofPain ViperNether Roshan",
    ),
    story_work(
        "Final Fantasy VII",
        "CloudStrife TifaLockhart Aerith BarretWallace RedNanaki YuffieKisaragi",
        "Sephiroth Jenova RufusShinra RenoTurk RudeTurk HojoShinra",
    ),
    story_work(
        "Persona Five",
        "RenAmamiya RyujiSakamoto AnnTakamaki YusukeKitagawa MakotoNiijima FutabaSakura",
        "MasayoshiShido GoroAkechi Kunikazu JunyaKanashiro Kamoshida Yaldabaoth",
    ),
    story_work(
        "Elden Ring",
        "Tarnished Melina RanniWitch BlaiddHalfwolf AlexanderJar Millicent",
        "Radagon MarikaQueen GodfreyLord MorgottKing MohgLord MaleniaBlade",
    ),
    story_work(
        "Dark Souls",
        "ChosenUndead SolaireAstora Siegmeyer AndreAstora Laurentius BigHatLogan",
        "GwynCinder NitoGravelord SeathScaleless FourKings ManusAbyss Artorias",
    ),
    story_work(
        "Sekiro",
        "Sekiro KuroHeir EmmaBlade IsshinAshina Sculptor DivineChild",
        "Genichiro OwlShinobi LadyButterfly DemonHatred CorruptedMonk GuardianApe",
    ),
    story_work(
        "Assassins Creed",
        "EzioAuditore Altair ConnorKenway EdwardKenway BayekSiwa Kassandra",
        "RodrigoBorgia CesareBorgia HaythamKenway WarrenVidic Starrick Flavius",
    ),
    story_work(
        "Resident Evil",
        "LeonKennedy ClaireRedfield ChrisRedfield JillValentine Rebecca AdaWong",
        "AlbertWesker WilliamBirkin OsmundSaddler AlexiaAshford NemesisTyrant MotherMiranda",
    ),
    story_work(
        "Devil May Cry",
        "DanteSparda VergilSparda NeroSparda LadyHunter TrishDemon NicoGoldstein",
        "Mundus Arkham Sanctus Urizen AriusDemon Nightmare",
    ),
    story_work(
        "Metal Gear",
        "SolidSnake Otacon JackRaiden Silverburgh RoyCampbell QuietSniper",
        "LiquidSnake SolidusSnake RevolverOcelot PsychoMantis SkullFace Volgin",
    ),
    story_work(
        "Mass Effect",
        "Shepard LiaraTsoni GarrusVakarian TaliZorah UrdnotWrex AshleyWilliams",
        "Harbinger SarenArterius IllusiveMan KaiLeng Sovereign CollectorChief",
    ),
    story_work(
        "Dragon Age",
        "GreyWarden Alistair Morrigan Leliana VarricTethras CassandraPent",
        "Corypheus Loghain Meredith Arishok Flemeth SolasDreadwolf",
    ),
    story_work(
        "The Elder Scrolls",
        "Dragonborn LydiaHousecarl Serana Jzargo Paarthurnax MjollLioness",
        "Alduin Miraak Harkon Ancano MercerFrey PotemaWolf",
    ),
    story_work(
        "Horizon",
        "AloyNora RostNora ErendVanguard VarlNora Sylens TalanahKhan",
        "HelisEclipse HadesCore Regalla ErikVisser GerardBieri Londra",
    ),
    story_work(
        "Nier Automata",
        "TwoBeeYorha NineEssYorha ATwoYorha Pascal Devola Popola",
        "AdamMachine EveMachine RedGirl KoshiMachine RoshiMachine GrunMachine",
    ),
    story_work(
        "Kingdom Hearts",
        "SoraKeyblade RikuKeyblade KairiLight DonaldMage GoofyKnight KingMickey",
        "Xehanort AnsemSeeker Xemnas Vanitas Marluxia Larxene",
    ),
    story_work(
        "Castlevania",
        "TrevorBelmont SyphaBelnades Alucard SimonBelmont RichterBelmont Shanoa",
        "Dracula Carmilla DeathReaper IsaacForge ShaftPriest Brauner",
    ),
    story_work(
        "The Legend of Zelda",
        "LinkHero ZeldaPrincess ImpaSheikah MidnaTwili SidonZora PurahSheikah",
        "Ganondorf ZantUsurper Ghirahim VaatiMage MajoraMask CalamityGanon",
    ),
    story_work(
        "Fire Emblem Three Houses",
        "BylethEisner Edelgard Dimitri ClaudeRiegan RheaSeiros Seteth",
        "Thales Kronya SolonMage Cornelia Nemesis Aelfric",
    ),
    story_work(
        "Xenoblade Chronicles",
        "ShulkMonado ReynFighter FioraHoms Dunban MeliaAntiqua RikiNopon",
        "ZanzaGod EgilMechon MetalFace Dickson Lorithia Mumkhar",
    ),
    story_work(
        "Avatar The Last Airbender",
        "AangAvatar Katara SokkaWarrior TophBeifong ZukoPrince SukiKyoshi",
        "OzaiFirelord AzulaPrincess ZhaoAdmiral CombustionMan LongFeng KohFacestealer",
    ),
    story_work(
        "Transformers",
        "OptimusPrime Bumblebee Ratchet Ironhide JazzAutobot ArceeAutobot",
        "Megatron Starscream Soundwave Shockwave Barricade Unicron",
    ),
    story_work(
        "Teenage Mutant Ninja Turtles",
        "Leonardo Raphael Donatello Michelangelo Splinter AprilOneil",
        "Shredder KrangUtrom BebopMutant Rocksteady BaxterStockman KaraiFoot",
    ),
    story_work(
        "Kung Fu Panda",
        "PoDragon Tigress Monkey CraneMaster ViperMaster Mantis",
        "TaiLung LordShen KaiCollector Chameleon WolfBoss BoarBandit",
    ),
)

INTRO = """# Bảng 960 bot: 160 PT x 6 người, rải vòng qua 6 bang để các mốc license
# 60/120/240/480/960 bot đều phân bố tương đối cân bằng giữa các bang.
# Ba bang phe Tống: ThiênMinh, TrườngVân, VânMộng.
# Ba bang phe Kim: HắcMinh, XíchDiễm, BắcMạc.
#
# Catalog có đúng 80 tác phẩm. Mỗi tác phẩm có đúng hai PT: một
# "Chính tuyến" và một "Đối nghịch"; nhãn tuyến được ghi sau tên tác phẩm.
#
# Mỗi PT có đúng 6 hệ phái khác nhau. Có thể trùng ngũ hành, nhưng không trùng
# môn phái hoặc hệ phái trong cùng PT. Môn phái/hệ phái của 110 PT mới được
# phối lại từ 50 mẫu PT đầu đã có trong dữ liệu.
#
# Cột Khu vực thường trú dùng dạng "ID - tên map". Sáu thành viên
# cùng PT luôn ở cùng một trong 8 tân thủ thôn hoặc 7 thành thị (map 1..8, 23..29).
#
# Tên nhân vật chỉ gồm chữ cái, không khoảng trắng/chữ số/ký hiệu, dài 5..14 ký tự.
# Tên Hán-Việt/tiếng Việt phải viết đúng dấu; tên ngoại ngữ chuẩn được giữ nguyên.
# Generator còn kiểm giới hạn tạo tên của server: tối thiểu 6 và không quá 31 byte trong gói Bishop,
# tối đa 16 ô hiển thị, và chỉ dùng ký tự nằm trong namewordfilter của server.
#
# Môn phái: 1 Thiếu Lâm | 2 Thiên Vương | 3 Đường Môn | 4 Ngũ Độc | 5 Nga My
#           6 Thúy Yên  | 7 Cái Bang    | 8 Thiên Nhẫn | 9 Võ Đang | 10 Côn Lôn
#           11 Minh Giáo | 12 Đoàn Thị
# Hệ phái: 1 hoặc 2, hoặc tên hệ tương ứng.
# Giới hạn giới tính: Thiếu Lâm chỉ nhận Nam, Nga My chỉ nhận Nữ.
#
# Sau khi sửa file này phải chạy: go run ./tools/accountpack
# rồi build lại loginprobe vì bảng tài khoản được nhúng vào executable.
"""


def split_table_row(line: str) -> list[str]:
    return [part.strip() for part in line.strip().strip("|").split("|")]


def load_rows(path: Path) -> list[list[str]]:
    rows: list[list[str]] = []
    seen_header = False
    source_header: list[str] | None = None
    for raw_line in path.read_text(encoding="utf-8-sig").splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        columns = split_table_row(line)
        if columns and columns[0].casefold() in {"stt", "sequence"}:
            if columns not in (HEADER, LEGACY_HEADER):
                raise ValueError("data header no longer matches the generator schema")
            source_header = columns
            seen_header = True
            continue
        if not seen_header:
            raise ValueError("account row appeared before the table header")
        if source_header is None or len(columns) != len(source_header):
            raise ValueError(f"row has {len(columns)} columns, expected {len(source_header or HEADER)}")
        if source_header == LEGACY_HEADER:
            columns.append("")
        rows.append(columns)
    return rows


def generated_usernames() -> list[str]:
    result = [
        USERNAME_RENAMES.get(prefix + suffix, prefix + suffix)
        for prefix in USERNAME_PREFIXES
        for suffix in USERNAME_SUFFIXES
    ]
    expected = TOTAL_ACCOUNTS - SEED_ACCOUNT_COUNT
    if len(result) != expected:
        raise AssertionError(f"username pool has {len(result)} entries, expected {expected}")
    return result


def format_story_work(title: str, side_label: str) -> str:
    if side_label not in STORY_SIDE_LABELS:
        raise ValueError(f"unsupported story side {side_label!r}")
    return f"{title} — {side_label}"


def parse_story_work(value: str) -> tuple[str, str]:
    title, separator, side_label = value.rpartition(" — ")
    if not separator or not title or side_label not in STORY_SIDE_LABELS:
        raise ValueError(f"invalid story work/side value {value!r}")
    return title, side_label


def strip_story_side(value: str) -> str:
    title, separator, side_label = value.rpartition(" — ")
    if separator and title and side_label in STORY_SIDE_LABELS:
        return title
    return value


def parse_home_area(value: str) -> HomeArea:
    lookup = {area.value.casefold(): area for area in HOME_AREAS}
    area = lookup.get(value.strip().casefold())
    if area is None:
        raise ValueError(f"unsupported home area {value!r}")
    return area


def validate_story_definitions() -> None:
    expected_new_works = TOTAL_WORKS - SEED_ACCOUNT_COUNT // (TEAM_SIZE * 2)
    if len(NEW_WORKS) != expected_new_works:
        raise AssertionError(f"new work pool has {len(NEW_WORKS)} entries, expected {expected_new_works}")
    seen_titles: set[str] = set()
    seen_roles: set[str] = set()
    for work in NEW_WORKS:
        title_key = work.title.casefold()
        if title_key in seen_titles:
            raise ValueError(f"duplicate new work title {work.title!r}")
        seen_titles.add(title_key)
        if len(work.parties) != 2:
            raise ValueError(f"work {work.title!r} must define exactly two parties")
        labels = {party.label for party in work.parties}
        if labels != set(STORY_SIDE_LABELS):
            raise ValueError(f"work {work.title!r} must define two distinct story sides")
        for party in work.parties:
            if len(party.roles) != TEAM_SIZE:
                raise ValueError(f"work {work.title!r} side {party.label!r} must contain six roles")
            common_prefix = party.roles[0].casefold()
            for role in party.roles[1:]:
                candidate = role.casefold()
                while common_prefix and not candidate.startswith(common_prefix):
                    common_prefix = common_prefix[:-1]
            if len(common_prefix) >= 3:
                raise ValueError(f"work {work.title!r} side {party.label!r} repeats prefix {common_prefix!r}")
            for role in party.roles:
                role_key = role.casefold()
                if role_key in seen_roles:
                    raise ValueError(f"new story rosters repeat role {role!r}")
                seen_roles.add(role_key)


def active_server_root(workspace: Path) -> Path:
    current = workspace / "server"
    if current.is_dir():
        return current
    return workspace / "Sever"


def validate_home_area_sources() -> str:
    workspace = Path(__file__).resolve().parents[3]
    server_root = active_server_root(workspace)
    expected = {area.map_id: area for area in HOME_AREAS}
    checked: list[str] = []

    gamecenter_worldset = server_root / "Gamecenter" / "setting" / "worldset.txt"
    if gamecenter_worldset.is_file():
        header = gamecenter_worldset.read_text(encoding="utf-8-sig").splitlines()[0].split("\t")
        expected_sets = [f"GAMESVR_SET_{index}" for index in range(1, 17)]
        if not header or header[0] != "MAP_ID" or header[1:17] != expected_sets or len(header) != 18:
            raise ValueError(
                "Gamecenter worldset header must contain GAMESVR_SET_1..GAMESVR_SET_16 exactly once"
            )
        checked.append("gamecenter-worldset")

    worldset = server_root / "Gameserver" / "setting" / "worldset.txt"
    if worldset.is_file():
        server_rows: dict[int, str] = {}
        for raw_line in worldset.read_text(encoding="utf-8-sig").splitlines():
            columns = raw_line.rstrip().split("\t")
            if not columns or not columns[0].isdigit():
                continue
            server_rows[int(columns[0])] = columns[-1].strip()
        for map_id, area in expected.items():
            if server_rows.get(map_id) != area.server_name:
                raise ValueError(
                    f"server worldset map {map_id} is {server_rows.get(map_id)!r}, expected {area.server_name!r}"
                )
        checked.append("worldset")

    database_candidates = (
        workspace / "private-assets" / "mapdata.db",
        Path(__file__).resolve().parents[2] / "build" / "private" / "mapdata.db",
    )
    database = next((path for path in database_candidates if path.is_file()), None)
    if database is not None:
        connection = sqlite3.connect(f"file:{database}?mode=ro", uri=True)
        try:
            rows = {
                int(map_id): (str(name), str(map_type))
                for map_id, name, map_type in connection.execute(
                    "SELECT map_id, name, map_type FROM maps WHERE map_id IN (%s)"
                    % ",".join("?" for _ in expected),
                    tuple(expected),
                )
            }
        finally:
            connection.close()
        for map_id, area in expected.items():
            if rows.get(map_id) != (area.server_name, area.map_type):
                raise ValueError(
                    f"mapdata map {map_id} is {rows.get(map_id)!r}, expected {(area.server_name, area.map_type)!r}"
                )
        checked.append("mapdata")

    if not checked:
        raise ValueError("cannot validate home areas: neither Server worldset nor mapdata.db is available")
    return "+".join(checked)


def balanced_partition(items: list[int], buckets: int) -> list[list[int]]:
    quotient, remainder = divmod(len(items), buckets)
    result: list[list[int]] = []
    cursor = 0
    for index in range(buckets):
        size = quotient + (1 if index < remainder else 0)
        result.append(items[cursor : cursor + size])
        cursor += size
    return result


def build_mixed_team_patterns(
    seed_patterns: list[list[tuple[str, str, str]]],
) -> list[list[tuple[str, str, str]]]:
    generated_team_count = TOTAL_TEAMS - len(seed_patterns)
    triple_counts = collections.Counter(triple for pattern in seed_patterns for triple in pattern)
    triples = sorted(triple_counts, key=lambda item: (item[1].casefold(), item[2].casefold(), item[0].casefold()))
    triple_indexes = {triple: index for index, triple in enumerate(triples)}

    common_factions = set.intersection(*(set(triple[1] for triple in pattern) for pattern in seed_patterns))
    seed_pattern_sets = {
        frozenset(triple_indexes[triple] for triple in pattern)
        for pattern in seed_patterns
    }

    candidates: list[tuple[int, ...]] = []
    for candidate in itertools.combinations(range(len(triples)), TEAM_SIZE):
        factions = {triples[index][1] for index in candidate}
        routes = {triples[index][2] for index in candidate}
        if len(factions) != TEAM_SIZE or len(routes) != TEAM_SIZE:
            continue
        if not common_factions.issubset(factions):
            continue
        if frozenset(candidate) in seed_pattern_sets:
            continue
        candidates.append(candidate)

    if len(candidates) < generated_team_count:
        raise ValueError("seed data does not provide enough distinct mixed team patterns")

    selected_indexes: set[int] = set()
    used_triples: collections.Counter[tuple[str, str, str]] = collections.Counter()
    selected: list[list[tuple[str, str, str]]] = []
    seed_team_count = len(seed_patterns)

    for team_index in range(generated_team_count):
        progress = team_index + 1

        def score(item: tuple[int, tuple[int, ...]]) -> tuple[int, tuple[int, ...]]:
            _, candidate = item
            balance = sum(
                triple_counts[triples[index]] * progress
                - used_triples[triples[index]] * seed_team_count
                for index in candidate
            )
            return balance, tuple(-index for index in candidate)

        candidate_index, candidate = max(
            (item for item in enumerate(candidates) if item[0] not in selected_indexes),
            key=score,
        )
        selected_indexes.add(candidate_index)
        pattern = [triples[index] for index in candidate]
        for triple in pattern:
            used_triples[triple] += 1

        # Rotate and reverse the stable combination so the leader slot is not
        # biased toward whichever faction sorts first.
        if (team_index // TEAM_SIZE) % 2:
            pattern.reverse()
        rotation = team_index % TEAM_SIZE
        pattern = pattern[rotation:] + pattern[:rotation]
        selected.append(pattern)

    return selected


def build_catalog(seed_rows: list[list[str]]) -> list[list[str]]:
    if len(seed_rows) < SEED_ACCOUNT_COUNT:
        raise ValueError(f"need at least {SEED_ACCOUNT_COUNT} seed rows, found {len(seed_rows)}")
    validate_story_definitions()

    rows = [row.copy() for row in seed_rows[:SEED_ACCOUNT_COUNT]]
    for index, row in enumerate(rows):
        team_index = index // TEAM_SIZE
        base_work = strip_story_side(row[6])
        base_work = SEED_WORK_RENAMES.get(base_work, base_work)
        row[6] = format_story_work(base_work, STORY_SIDE_LABELS[team_index % 2])
        row[11] = SEED_ROLE_RENAMES.get(row[11], row[11])
    for work_index in range(SEED_ACCOUNT_COUNT // (TEAM_SIZE * 2)):
        first_team = rows[work_index * TEAM_SIZE * 2][6]
        second_team = rows[(work_index * 2 + 1) * TEAM_SIZE][6]
        first_title, first_side = parse_story_work(first_team)
        second_title, second_side = parse_story_work(second_team)
        if first_title != second_title or {first_side, second_side} != set(STORY_SIDE_LABELS):
            raise ValueError(f"seed work pair {work_index + 1} is not a protagonist/opponent pair")
    seed_patterns: list[list[tuple[str, str, str]]] = []
    for start in range(0, SEED_ACCOUNT_COUNT, TEAM_SIZE):
        seed_patterns.append([(row[12], row[13], row[14]) for row in rows[start : start + TEAM_SIZE]])
    mixed_patterns = build_mixed_team_patterns(seed_patterns)

    usernames = generated_usernames()
    for new_index in range(TOTAL_ACCOUNTS - SEED_ACCOUNT_COUNT):
        team_offset, position_offset = divmod(new_index, TEAM_SIZE)
        sequence = SEED_ACCOUNT_COUNT + new_index + 1
        gender, faction, route = mixed_patterns[team_offset][position_offset]
        work = NEW_WORKS[team_offset // 2]
        party = work.parties[team_offset % 2]

        row = [""] * len(HEADER)
        row[6] = format_story_work(work.title, party.label)
        row[9] = usernames[new_index]
        row[10] = f"{PASSWORD_WORDS[(sequence - 1) % len(PASSWORD_WORDS)]}{sequence:03d}!"
        row[11] = party.roles[position_offset]
        row[12] = gender
        row[13] = faction
        row[14] = route
        rows.append(row)

    team_leaders = {
        team: rows[(team - 1) * TEAM_SIZE][11]
        for team in range(1, TOTAL_TEAMS + 1)
    }

    guild_teams: dict[int, list[int]] = {index: [] for index in range(len(GUILDS))}
    for team in range(1, TOTAL_TEAMS + 1):
        guild_teams[(team - 1) % len(GUILDS)].append(team)

    team_kin: dict[int, tuple[Guild, str, str, str, str]] = {}
    for guild_index, guild in enumerate(GUILDS):
        partitions = balanced_partition(guild_teams[guild_index], len(guild.kins))
        for kin_index, team_numbers in enumerate(partitions):
            leader_team = team_numbers[0]
            leader_row = rows[(leader_team - 1) * TEAM_SIZE]
            assistant_row = rows[(leader_team - 1) * TEAM_SIZE + 1]
            office = KIN_OFFICES[kin_index]
            for team in team_numbers:
                team_kin[team] = (guild, guild.kins[kin_index], leader_row[11], assistant_row[11], office)

    for index, row in enumerate(rows):
        sequence = index + 1
        team = index // TEAM_SIZE + 1
        position = index % TEAM_SIZE + 1
        team_code = f"PT{team:03d}"
        leader_name = team_leaders[team]
        guild, kin_name, kin_leader, kin_assistant, office = team_kin[team]
        _, story_side = parse_story_work(row[6])
        home_area = HOME_AREAS[(team - 1) % len(HOME_AREAS)]

        row[0] = f"{sequence:03d}"
        row[1] = f"{team:03d}"
        row[2] = team_code
        row[3] = leader_name
        row[4] = str(position)
        row[5] = "Đội trưởng" if position == 1 else "Thành viên"
        row[7] = guild.side
        row[8] = guild.name
        row[15] = kin_name
        row[16] = f"{kin_leader} ({office})"
        row[17] = kin_assistant

        if row[11].casefold() == kin_leader.casefold():
            row[18] = "Tộc trưởng"
            row[19] = f"Thủ lĩnh / {office}"
        elif row[11].casefold() == kin_assistant.casefold():
            row[18] = "Tộc phó"
            row[19] = "Bang viên"
        else:
            row[18] = "Tộc viên"
            row[19] = "Bang viên"
        row[20] = (
            f"{team_code} - Nhánh {story_side} - Phe {guild.side} - Bang {guild.name} - Tộc {kin_name} - "
            f"{row[5]}; đội trưởng {leader_name}"
        )
        row[21] = home_area.value

    return rows


def server_allowed_characters() -> set[str] | None:
    workspace = Path(__file__).resolve().parents[3]
    server_root = active_server_root(workspace)
    paths = (
        server_root / "Gamecenter" / "setting" / "namewordfilter.txt",
        server_root / "Gameserver" / "setting" / "namewordfilter.txt",
        server_root / "Goddess" / "kg_goddess_namewordfilter.txt",
    )
    existing = [path for path in paths if path.is_file()]
    if not existing:
        return None
    if len(existing) != len(paths):
        missing = ", ".join(str(path) for path in paths if not path.is_file())
        raise ValueError(f"server namewordfilter set is incomplete: {missing}")
    filters = [
        {line.strip() for line in path.read_text(encoding="utf-8-sig").splitlines() if line.strip()}
        for path in paths
    ]
    return set.intersection(*filters)


def display_width(value: str) -> int:
    # Mirror the Windows server's UTF-16 width rule: code units 0..255 use one
    # display cell; higher values use CharShowWidth=2.
    return sum(1 if ord(character) <= 0xFF else 2 for character in value)


def validate(rows: list[list[str]]) -> dict[str, object]:
    if len(rows) != TOTAL_ACCOUNTS:
        raise ValueError(f"catalog has {len(rows)} accounts, expected {TOTAL_ACCOUNTS}")

    validate_story_definitions()
    home_source = validate_home_area_sources()
    allowed_characters = server_allowed_characters()
    seen_users: set[str] = set()
    seen_roles: set[str] = set()
    team_rows: dict[int, list[list[str]]] = collections.defaultdict(list)
    guild_rows: dict[str, list[list[str]]] = collections.defaultdict(list)

    for index, row in enumerate(rows):
        if len(row) != len(HEADER):
            raise ValueError(f"row {index + 1} has {len(row)} columns")
        sequence = index + 1
        team = index // TEAM_SIZE + 1
        position = index % TEAM_SIZE + 1
        if int(row[0]) != sequence or int(row[1]) != team or int(row[4]) != position:
            raise ValueError(f"row {sequence} has inconsistent STT/team/position")
        if row[2] != f"PT{team:03d}":
            raise ValueError(f"row {sequence} has invalid team code {row[2]!r}")
        parse_story_work(row[6])
        parse_home_area(row[21])

        username_key = row[9].casefold()
        if username_key in seen_users:
            raise ValueError(f"duplicate username {row[9]!r}")
        if not re.fullmatch(r"[A-Za-z0-9_]{6,16}", row[9]):
            raise ValueError(f"invalid username {row[9]!r}")
        if not 6 <= len(row[10]) <= 36:
            raise ValueError(f"invalid password length for {row[9]!r}")
        seen_users.add(username_key)

        role = row[11]
        role_key = role.casefold()
        if role_key in seen_roles:
            raise ValueError(f"duplicate role name {role!r}")
        if any(not character.isalpha() for character in role):
            raise ValueError(f"role name must contain Unicode letters only: {role!r}")
        if unicodedata.normalize("NFC", role) != role:
            raise ValueError(f"role name must use NFC Unicode normalization: {role!r}")
        if not 5 <= len(role) <= 14:
            raise ValueError(f"role name must have 5..14 characters: {role!r}")
        role_bytes = len(role.encode("utf-8"))
        if not 6 <= role_bytes <= 31:
            raise ValueError(f"role name violates the server's 6..31-byte limit: {role!r}")
        if display_width(role) > 16:
            raise ValueError(f"role name exceeds server RoleNameShowLen=16: {role!r}")
        if allowed_characters is not None:
            forbidden = sorted({character for character in role if character not in allowed_characters})
            if forbidden:
                raise ValueError(f"role name uses characters outside server namewordfilter: {role!r}: {forbidden}")
        folded_role = role.casefold()
        if any(blocked in folded_role for blocked in ("<enter", "<color", "<bclr", "<link", "falun", "fuck")):
            raise ValueError(f"role name matches an ASCII server filter: {role!r}")
        if role.endswith("AI"):
            raise ValueError(f"role name still has a synthetic AI suffix: {role!r}")
        seen_roles.add(role_key)

        team_rows[team].append(row)
        guild_rows[row[8]].append(row)

    if len(team_rows) != TOTAL_TEAMS or any(len(group) != TEAM_SIZE for group in team_rows.values()):
        raise ValueError("catalog does not contain 160 complete six-person teams")

    for team, group in team_rows.items():
        leader = group[0][11]
        if any(row[3].casefold() != leader.casefold() for row in group):
            raise ValueError(f"team {team} has inconsistent leader metadata")
        if len({row[13].casefold() for row in group}) != TEAM_SIZE:
            raise ValueError(f"team {team} repeats a faction")
        if len({row[14].casefold() for row in group}) != TEAM_SIZE:
            raise ValueError(f"team {team} repeats a route")
        if len({(row[8].casefold(), row[15].casefold()) for row in group}) != 1:
            raise ValueError(f"team {team} crosses a guild or kin boundary")
        story_values = {parse_story_work(row[6]) for row in group}
        if len(story_values) != 1:
            raise ValueError(f"team {team} mixes story works or sides")
        _, story_side = next(iter(story_values))
        expected_camp = "Tống" if story_side == STORY_SIDE_LABELS[0] else "Kim"
        if {row[7] for row in group} != {expected_camp}:
            raise ValueError(f"team {team} story side {story_side!r} must use camp {expected_camp}")
        if len({row[21].casefold() for row in group}) != 1:
            raise ValueError(f"team {team} crosses home areas")

    work_teams: dict[str, dict[int, str]] = collections.defaultdict(dict)
    home_team_counts: collections.Counter[str] = collections.Counter()
    for team, group in team_rows.items():
        title, story_side = parse_story_work(group[0][6])
        work_teams[title][team] = story_side
        home_team_counts[parse_home_area(group[0][21]).value] += 1
    if len(work_teams) != TOTAL_WORKS:
        raise ValueError(f"catalog has {len(work_teams)} story works, expected exactly {TOTAL_WORKS}")
    for title, parties in work_teams.items():
        if len(parties) > 2:
            raise ValueError(f"story work {title!r} has more than two parties")
        if len(parties) != 2:
            raise ValueError(f"story work {title!r} has {len(parties)} parties, expected exactly two")
        if set(parties.values()) != set(STORY_SIDE_LABELS):
            raise ValueError(f"story work {title!r} does not have two distinct side labels")
    if set(home_team_counts) != {area.value for area in HOME_AREAS}:
        raise ValueError(f"home-area vocabulary mismatch: {sorted(home_team_counts)}")
    if max(home_team_counts.values()) - min(home_team_counts.values()) > 1:
        raise ValueError(f"home areas are not team-balanced: {dict(home_team_counts)}")

    team_patterns = [
        tuple((row[12], row[13], row[14]) for row in team_rows[team])
        for team in range(1, TOTAL_TEAMS + 1)
    ]
    seed_patterns = team_patterns[: SEED_ACCOUNT_COUNT // TEAM_SIZE]
    mixed_patterns = team_patterns[SEED_ACCOUNT_COUNT // TEAM_SIZE :]
    seed_triples = {triple for pattern in seed_patterns for triple in pattern}
    seed_pattern_sets = {frozenset(pattern) for pattern in seed_patterns}
    mixed_pattern_sets = [frozenset(pattern) for pattern in mixed_patterns]
    if len(set(mixed_pattern_sets)) != len(mixed_pattern_sets):
        raise ValueError("generated teams contain duplicate mixed patterns")
    if any(pattern in seed_pattern_sets for pattern in mixed_pattern_sets):
        raise ValueError("a generated team still copies a complete seed pattern")
    if any(triple not in seed_triples for pattern in mixed_patterns for triple in pattern):
        raise ValueError("a generated team uses a faction triple outside the seed data")

    common_factions = set.intersection(*(set(triple[1] for triple in pattern) for pattern in seed_patterns))
    if any(not common_factions.issubset({triple[1] for triple in pattern}) for pattern in mixed_patterns):
        raise ValueError("a generated team dropped a faction shared by every seed team")

    seed_triple_counts = collections.Counter(triple for pattern in seed_patterns for triple in pattern)
    mixed_triple_counts = collections.Counter(triple for pattern in mixed_patterns for triple in pattern)
    seed_team_count = len(seed_patterns)
    mixed_team_count = len(mixed_patterns)
    for triple, seed_count in seed_triple_counts.items():
        scaled_delta = abs(mixed_triple_counts[triple] * seed_team_count - seed_count * mixed_team_count)
        if scaled_delta > seed_team_count * 2:
            raise ValueError(f"generated team mix is unbalanced for {triple}: delta={scaled_delta}")

    expected_guilds = {guild.name for guild in GUILDS}
    if set(guild_rows) != expected_guilds:
        raise ValueError(f"guild set mismatch: {sorted(guild_rows)}")

    guild_stats: dict[str, dict[str, object]] = {}
    seen_kins: set[str] = set()
    for guild in GUILDS:
        group = guild_rows[guild.name]
        if {row[7] for row in group} != {guild.side}:
            raise ValueError(f"guild {guild.name} is not fixed to side {guild.side}")
        kin_groups: dict[str, list[list[str]]] = collections.defaultdict(list)
        for row in group:
            kin_groups[row[15]].append(row)
        if set(kin_groups) != set(guild.kins):
            raise ValueError(f"guild {guild.name} has the wrong kin set")
        duplicate_kins = seen_kins.intersection(name.casefold() for name in kin_groups)
        if duplicate_kins:
            raise ValueError(f"kin names are reused across guilds: {sorted(duplicate_kins)}")
        seen_kins.update(name.casefold() for name in kin_groups)
        kin_sizes = sorted(len(members) for members in kin_groups.values())
        if any(size < 36 or size > 42 for size in kin_sizes):
            raise ValueError(f"guild {guild.name} has a kin outside the server 36..42 target: {kin_sizes}")
        office_counts: collections.Counter[str] = collections.Counter()
        for kin_name, members in kin_groups.items():
            leader_metadata = {row[16] for row in members}
            assistants = {row[17] for row in members}
            if len(leader_metadata) != 1 or len(assistants) != 1:
                raise ValueError(f"kin {kin_name} has inconsistent leader or assistant metadata")
            metadata = next(iter(leader_metadata))
            match = re.fullmatch(r"(.+) \((Bang chủ|Phó bang chủ|Trưởng lão)\)", metadata)
            if match is None:
                raise ValueError(f"kin {kin_name} has invalid leader metadata {metadata!r}")
            leader_name, office = match.groups()
            assistant_name = next(iter(assistants))
            office_counts[office] += 1
            roles = {row[11].casefold(): row for row in members}
            if leader_name.casefold() not in roles or assistant_name.casefold() not in roles:
                raise ValueError(f"kin {kin_name} leader or assistant is outside the kin")
            if roles[leader_name.casefold()][4] != "1":
                raise ValueError(f"kin {kin_name} leader is not a team leader")
            if leader_name.casefold() == assistant_name.casefold():
                raise ValueError(f"kin {kin_name} leader and assistant are the same role")
        if office_counts != collections.Counter({"Bang chủ": 1, "Phó bang chủ": 1, "Trưởng lão": 2}):
            raise ValueError(f"guild {guild.name} has invalid office allocation: {dict(office_counts)}")
        guild_stats[guild.name] = {
            "side": guild.side,
            "bots": len(group),
            "teams": len(group) // TEAM_SIZE,
            "kin_sizes": kin_sizes,
        }

    prefix_stats: dict[int, dict[str, int]] = {}
    for limit in (60, 120, 240, 480, 960):
        counts = collections.Counter(row[8] for row in rows[:limit])
        if max(counts.values()) - min(counts.values()) > TEAM_SIZE:
            raise ValueError(f"license prefix {limit} is not guild-balanced: {dict(counts)}")
        prefix_stats[limit] = {guild.name: counts[guild.name] for guild in GUILDS}

    return {
        "guilds": guild_stats,
        "prefixes": prefix_stats,
        "factions": collections.Counter(row[13] for row in rows),
        "routes": collections.Counter(row[14] for row in rows),
        "role_min": min(len(row[11]) for row in rows),
        "role_max": max(len(row[11]) for row in rows),
        "display_max": max(display_width(row[11]) for row in rows),
        "server_filter_checked": allowed_characters is not None,
        "mixed_patterns": len(mixed_pattern_sets),
        "works": len(work_teams),
        "home_teams": dict(home_team_counts),
        "home_source": home_source,
    }


def format_row(row: list[str]) -> str:
    return "| " + " | ".join(row) + " |"


def write_catalog(rows: list[list[str]]) -> None:
    output = INTRO.rstrip() + "\n\n" + format_row(HEADER) + "\n"
    output += "\n".join(format_row(row) for row in rows) + "\n"
    DATA_PATH.write_text(output, encoding="utf-8", newline="\n")


def print_stats(stats: dict[str, object]) -> None:
    print(
        f"OK: {TOTAL_ACCOUNTS} bot, {TOTAL_TEAMS} PT, {stats['works']} tác phẩm, "
        f"{len(GUILDS)} bang, 24 tộc"
    )
    for guild in GUILDS:
        item = stats["guilds"][guild.name]
        print(
            f"  {guild.name:<12} phe={item['side']:<4} bot={item['bots']:>3} "
            f"PT={item['teams']:>2} tộc={','.join(str(value) for value in item['kin_sizes'])}"
        )
    print("License prefixes:")
    for limit, counts in stats["prefixes"].items():
        summary = ", ".join(f"{guild.name}={counts[guild.name]}" for guild in GUILDS)
        print(f"  {limit:>3}: {summary}")
    print(
        f"Tên nhân vật: {stats['role_min']}..{stats['role_max']} ký tự, "
        f"display width tối đa {stats['display_max']}, "
        f"server filter={'đã kiểm' if stats['server_filter_checked'] else 'không tìm thấy'}"
    )
    print(f"Phối đội mới: {stats['mixed_patterns']} mẫu riêng, không sao chép nguyên PT seed")
    print(f"Khu vực thường trú ({stats['home_source']}):")
    for area in HOME_AREAS:
        print(f"  {area.value:<24} PT={stats['home_teams'][area.value]}")
    print("Môn phái:", ", ".join(f"{name}={count}" for name, count in sorted(stats["factions"].items())))
    print("Hệ phái:", ", ".join(f"{name}={count}" for name, count in sorted(stats["routes"].items())))


def main() -> None:
    if hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser()
    parser.add_argument("--write", action="store_true", help="regenerate data.txt from its first 300 seed accounts")
    args = parser.parse_args()

    source_rows = load_rows(DATA_PATH)
    if args.write:
        rows = build_catalog(source_rows)
        stats = validate(rows)
        write_catalog(rows)
    else:
        rows = source_rows
        stats = validate(rows)
    print_stats(stats)


if __name__ == "__main__":
    main()
