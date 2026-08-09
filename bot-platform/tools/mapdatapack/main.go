// Command mapdatapack appends an authenticated, per-build encrypted map
// database to loginprobe.exe.
package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"os"

	"kiemthe/bot-platform/bot-runtime/mapdata"
)

func main() {
	database := flag.String("db", "mapdata.db", "source SQLite map database")
	executable := flag.String("exe", "loginprobe.exe", "target executable")
	verify := flag.Bool("verify", false, "verify and open an already protected executable")
	flag.Parse()
	if *verify {
		verifyExecutable(*executable)
		return
	}

	info, err := mapdata.AppendProtectedDatabase(*executable, *database)
	if err != nil {
		fmt.Fprintf(os.Stderr, "MAPDATAPACK_ERROR error=%q\n", err)
		os.Exit(1)
	}
	fmt.Printf("MAPDATAPACK_OK plain_bytes=%d protected_bytes=%d sha256=%s executable_sha256=%s key_id=%s executable=%q\n",
		info.PlainBytes, info.ProtectedBytes, hex.EncodeToString(info.SHA256[:]),
		hex.EncodeToString(info.ExecutableSHA256[:]), hex.EncodeToString(info.KeyID[:]), *executable)
}

func verifyExecutable(executable string) {
	library, stats, info, err := mapdata.OpenProtectedLibrary(executable, 1)
	if err != nil {
		fmt.Fprintf(os.Stderr, "MAPDATAVERIFY_ERROR error=%q\n", err)
		os.Exit(1)
	}
	if err := library.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "MAPDATAVERIFY_ERROR error=%q\n", err)
		os.Exit(1)
	}
	fmt.Printf("MAPDATAVERIFY_OK plain_bytes=%d protected_bytes=%d sha256=%s key_id=%s maps=%d resources=%d traps=%d executable=%q\n",
		info.PlainBytes, info.ProtectedBytes, hex.EncodeToString(info.SHA256[:]),
		hex.EncodeToString(info.KeyID[:]), stats.Maps, stats.Resources, stats.Traps, executable)
}
