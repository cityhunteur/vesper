//! T-VPD-1. Symbolic Kani verification of production control-plane guards.
#[path = "../src/api/guards.rs"]
mod guards;

use guards::{
    BODY_LIMIT, DEFAULT_MEMORY_HOTPLUG_BLOCK_SIZE_MIB, DEFAULT_MEMORY_HOTPLUG_SLOT_SIZE_MIB,
    GuardRejection, HotplugConfigError, body_within_limit, check_memory_hotplug_bounds,
    state_guard_rejection,
};

#[kani::proof]
fn body_limit_exact_boundary() {
    let declared: Option<u64> = if kani::any() {
        Some(kani::any())
    } else {
        None
    };
    let ok = body_within_limit(declared);
    match declared {
        None => {
            assert!(ok);
        }
        Some(n) => {
            assert_eq!(ok, n <= (BODY_LIMIT as u64));
        }
    }
    assert_eq!(BODY_LIMIT, 2 * 1024 * 1024);
}

#[kani::proof]
fn state_guard_complete_matrix() {
    let preboot_only: bool = kani::any();
    let postboot_only: bool = kani::any();
    let vm_is_preboot: bool = kani::any();
    kani::assume(!(preboot_only && postboot_only));

    let res = state_guard_rejection(preboot_only, postboot_only, vm_is_preboot);
    if preboot_only && !vm_is_preboot {
        assert_eq!(res, Some(GuardRejection::PreBootRequired));
    } else if postboot_only && vm_is_preboot {
        assert_eq!(res, Some(GuardRejection::PostBootRequired));
    } else {
        assert_eq!(res, None);
    }
}

#[kani::proof]
fn memory_hotplug_rejects_zero_divisors_unbounded() {
    let block: usize = kani::any();
    let slot: usize = kani::any();
    let total: usize = kani::any();
    kani::assume(block < DEFAULT_MEMORY_HOTPLUG_BLOCK_SIZE_MIB || slot < DEFAULT_MEMORY_HOTPLUG_SLOT_SIZE_MIB);
    let res = check_memory_hotplug_bounds(block, slot, total);
    assert!(res.is_err());
    if block < DEFAULT_MEMORY_HOTPLUG_BLOCK_SIZE_MIB {
        assert_eq!(res, Err(HotplugConfigError::BlockTooSmall));
    }
}

#[kani::proof]
fn memory_hotplug_bounds_sound_through_64gib() {
    let block: usize = kani::any::<u16>() as usize;
    let slot: usize = kani::any::<u16>() as usize;
    let total: usize = kani::any::<u16>() as usize;
    let res = check_memory_hotplug_bounds(block, slot, total);
    let expected_ok = block >= DEFAULT_MEMORY_HOTPLUG_BLOCK_SIZE_MIB
        && block.is_power_of_two()
        && slot >= DEFAULT_MEMORY_HOTPLUG_SLOT_SIZE_MIB
        && slot % block == 0
        && total >= slot
        && total % slot == 0;
    assert_eq!(res.is_ok(), expected_ok);
    if res.is_ok() {
        assert!(block >= 2);
        assert!(slot >= 128);
        assert!(total >= 128);
        assert_eq!(total % block, 0);
    }
}
