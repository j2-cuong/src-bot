// Package licenseguard implements the offline, machine-bound license contract
// used by loginprobe and the local issuer UI.
//
// Files in the configured directory:
//
//   - license.install: DPAPI LocalMachine-protected Ed25519 installation key
//     and the highest accepted license generation.
//   - activation-request.ktact: a signed KTACT1 request safe to send to the
//     offline issuer. Machine signals are domain-separated SHA-256 digests;
//     raw hardware identifiers are never exported.
//   - license.lic: a KTLIC1 envelope signed by the trusted issuer key.
//   - license.state: DPAPI LocalMachine-protected rollback and clock state.
//
// KTACT1 and KTLIC1 envelopes sign the decoded payload bytes exactly as stored
// in the envelope. Verifiers must not decode and re-marshal a payload before
// checking its Ed25519 signature.
//
// The JSON contracts use Unix seconds for all timestamps. The signals object
// is map[string]string. Version 1 emits at least two of machine_guid,
// smbios_uuid, and system_volume_serial when available. Each value is unpadded base64url of
// SHA-256("kiemthe-license-signal-v1\x00" || signalName || "\x00" || normalizedValue).
package licenseguard
