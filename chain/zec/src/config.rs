use once_cell::sync::OnceCell;
use tracing::{info, warn};
use tracing_subscriber::{fmt, layer::SubscriberExt, registry, util::SubscriberInitExt, EnvFilter};

use crate::error::ZecError;
use crate::network::Network;
use orchard::circuit::{OrchardCircuitVersion, ProvingKey};
use zcash_proofs::prover::LocalTxProver;

// Lazy static provers - loaded only when first accessed
static SAPLING_PROVER: OnceCell<LocalTxProver> = OnceCell::new();
// One proving key per Orchard circuit version (the circuit changed at NU6.3/Ironwood).
static ORCHARD_PROVER_POST_NU6_2: OnceCell<ProvingKey> = OnceCell::new();
static ORCHARD_PROVER_POST_NU6_3: OnceCell<ProvingKey> = OnceCell::new();

pub fn init_zec() -> Result<(), ZecError> {
    init_logger();
    Ok(())
}

pub fn sapling_prover() -> Result<&'static LocalTxProver, ZecError> {
    // Sapling params are compiled into the library via zcash_proofs'
    // bundled-prover feature, so prover initialization needs no filesystem
    // or network access. This replaces the previous on-demand download
    // through minreq, which pinned a vulnerable rustls-webpki (Least
    // Authority Issue F).
    let prover_ref = SAPLING_PROVER.get_or_init(|| {
        info!("Loading bundled Sapling prover...");
        let prover = LocalTxProver::bundled();
        info!("Sapling prover loaded successfully.");
        prover
    });
    Ok(prover_ref)
}

pub fn orchard_prover(
    circuit_version: OrchardCircuitVersion,
) -> Result<&'static ProvingKey, ZecError> {
    let cell = match circuit_version {
        OrchardCircuitVersion::InsecurePreNu6_2 => {
            // Only useful for reconstructing the historical verifying key —
            // never build a proving key for the insecure circuit.
            return Err(ZecError::InitError(
                "refusing to build an Orchard prover for the insecure pre-NU6.2 circuit".into(),
            ));
        }
        OrchardCircuitVersion::FixedPostNu6_2 => &ORCHARD_PROVER_POST_NU6_2,
        OrchardCircuitVersion::PostNu6_3 => &ORCHARD_PROVER_POST_NU6_3,
    };
    let p = cell.get_or_init(|| {
        info!("Loading Orchard prover ({circuit_version:?})...");
        let prover = ProvingKey::build(circuit_version);
        info!("Orchard prover loaded successfully.");
        prover
    });
    Ok(p)
}

// Optional: Load both provers at once if needed
pub fn preload_provers() -> Result<(), ZecError> {
    sapling_prover()?;
    orchard_prover(OrchardCircuitVersion::PostNu6_3)?;
    Ok(())
}

pub fn init_logger() {
    // Reads filter configuration from RUST_LOG environment variable
    // Example RUST_LOG values:
    //   RUST_LOG=info                (Show info, warn, error)
    //   RUST_LOG=debug               (Show debug, info, warn, error)
    //   RUST_LOG=trace               (Show all levels)
    //   RUST_LOG=warn,my_crate=debug (Show warn+ globally, but debug+ for your crate)
    //   RUST_LOG=error               (Show only errors)
    let filter = EnvFilter::try_from_default_env().unwrap_or_else(|_| EnvFilter::new("info")); // Default to "info" if RUST_LOG not set

    // Customize the fmt::Layer
    let format_layer = fmt::layer()
        .with_level(true) // Show log level
        .with_target(true) // Show module path
        .with_thread_ids(true) // Show thread ID
        .with_timer(fmt::time::UtcTime::rfc_3339());
    // .with_file(true)
    // .with_line_number(true)

    match tracing_subscriber::registry()
        .with(format_layer)
        .with(filter)
        .try_init()
    {
        Ok(()) => info!("Logger initialized successfully."),
        Err(e) => {
            // Log a warning if it's already initialized, or potentially error on other issues.
            warn!(
                "Logger initialization failed or logger already initialized: {}",
                e
            );
        }
    }
}


