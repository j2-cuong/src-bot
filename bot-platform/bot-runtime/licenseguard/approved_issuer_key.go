package licenseguard

// approvedIssuerPublicKeySHA256 is the independently approved SHA-256 digest
// of the raw 32-byte Ed25519 issuer public key, encoded as 64 lowercase hex
// characters. Provision this value manually; key-generation tooling must never
// update this trust anchor. An empty value keeps the runtime fail-closed.
const approvedIssuerPublicKeySHA256 = "63d87943b51c4200b61e1b3e00dfda60909fa50652f18c1c9f86b73b73a587eb"
