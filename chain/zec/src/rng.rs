//! System randomness for signing nonces and proving. Deterministic tx
//! construction uses a seeded ChaCha20Rng instead (see tx::rng_from_ptx).

use rand::rngs::SysRng;
use rand_core::UnwrapErr;

/// An infallible system RNG; panics only if the OS entropy source fails.
pub(crate) fn os_rng() -> UnwrapErr<SysRng> {
    UnwrapErr(SysRng)
}
