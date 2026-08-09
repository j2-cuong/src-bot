package licenseguard

// trustedIssuerPublicKeyBytes is a compile-safe placeholder. Replace this file
// through the issuer-key export workflow before a production build. Guard.Open
// fails closed while all bytes remain zero.
var trustedIssuerPublicKeyBytes = [32]byte{}

func trustedIssuerPublicKeyMaterial() [32]byte {
	return trustedIssuerPublicKeyBytes
}
