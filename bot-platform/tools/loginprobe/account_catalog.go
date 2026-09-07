package main

import "kiemthe/bot-platform/bot-runtime/accountvault"

// [FIX_PACKAGE_DROP_ACCOUNT_TXT 2026-09-07] Ca ban release lan ban chan doan deu
// doc danh muc tai khoan nhung san trong exe. Truoc day ban chan doan doc
// data_account.txt dat canh exe, nghia la goi phat hanh mang theo mat khau dang
// van ban thuan va build phai nhan lai file do moi lan. Ban chan doan van khong
// dung khoa build (xem embedded_protector_diagnostic.go), chi khac o cho du lieu
// da nam trong exe nen khong con file roi de lo.
func openAccountCatalog(journalPath string) (*accountvault.Vault, error) {
	return accountvault.Open(journalPath)
}
