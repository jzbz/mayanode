package constants

// All strings used in Mimir keys should be recorded here and referred to from elsewhere,
// except for strings referring to arbitrary Assets/Chains.
// Each string should clearly indicate its usage for the final Mimir key (key, template, reference)
// and no Mimir key should require the combination of more than two strings.
const (
	MimirTemplateConfMultiplierBasisPoints = "ConfMultiplierBasisPoints-%s" // Use with Chain
	MimirTemplateMaxConfirmations          = "MaxConfirmations-%s"          // Use with Chain
	MimirTemplateSwapSlipBasisPointsMin    = "SwapSlipBasisPointsMin-%s"    // Use with MimirRef
	MimirTemplateRevShareMAYAName          = "REVSHARE-%s"                  // Use with MAYAName (e.g., REVSHARE-foobar)
	// MimirTemplateSkipSignerCache is read by bifrost only (no state-machine use):
	// while it is positive, an expired signer cache entry whose broadcast is
	// definitively absent from the chain lets the outbound be re-signed.
	MimirTemplateSkipSignerCache = "SkipSignerCache%s" // Use with Chain (e.g. SkipSignerCacheBTC)
	// MimirKeySOLAnchorMarginSeconds is read by bifrost only (no state-machine
	// use), at the keysign height: the seconds the SOL consensus blockhash target
	// steps back from the keysign block time. Unset or <= 0 = compiled default.
	MimirKeySOLAnchorMarginSeconds = "SOLAnchorMarginSeconds" // Key
	// MimirKeyZECSaplingOutputsDisabled is admin-only. From network version
	// 1.135.5, while it is positive, ZEC outbounds are paid on a transparent
	// receiver only: ZIP 219 (NU8) makes a Sapling output funded from the
	// transparent vault consensus-invalid. Set it when NU8 activates on mainnet.
	MimirKeyZECSaplingOutputsDisabled = "ZECSaplingOutputsDisabled" // Key

	MimirRefL1           = "L1"           // Use with SwapSlipBasisPoints
	MimirRefSynth        = "Synth"        // Use with SwapSlipBasisPoints
	MimirRefTradeAccount = "TradeAccount" // Use with SwapSlipBasisPoints
)
