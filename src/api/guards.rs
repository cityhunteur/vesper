//! Pure, Kani-verified control-plane request and configuration guards (`T-VPD-1`).

/// Largest request body accepted by `vesperd` (`TD-019`).
pub const BODY_LIMIT: usize = 2 * 1024 * 1024;
pub const DEFAULT_MEMORY_HOTPLUG_BLOCK_SIZE_MIB: usize = 2;
pub const DEFAULT_MEMORY_HOTPLUG_SLOT_SIZE_MIB: usize = 128;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum GuardRejection {
    PostBootRequired,
    PreBootRequired,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum HotplugConfigError {
    BlockTooSmall,
    BlockNotPowerOfTwo,
    SlotTooSmall,
    SlotNotMultipleOfBlock,
    TotalTooSmall,
    TotalNotMultipleOfSlot,
}

/// Returns `true` iff an optional `Content-Length` header is within `BODY_LIMIT`.
pub fn body_within_limit(declared: Option<u64>) -> bool {
    !declared.is_some_and(|n| n > BODY_LIMIT as u64)
}

/// Pure state-guard decision for `validate_state_guard`.
pub fn state_guard_rejection(
    preboot_only: bool,
    postboot_only: bool,
    vm_is_preboot: bool,
) -> Option<GuardRejection> {
    if preboot_only && !vm_is_preboot {
        Some(GuardRejection::PreBootRequired)
    } else if postboot_only && vm_is_preboot {
        Some(GuardRejection::PostBootRequired)
    } else {
        None
    }
}

/// Pure validation decision for `MemoryHotplugConfig::validate` (pinned Firecracker v1.16.0).
pub fn check_memory_hotplug_bounds(
    block_size_mib: usize,
    slot_size_mib: usize,
    total_size_mib: usize,
) -> Result<(), HotplugConfigError> {
    if block_size_mib < DEFAULT_MEMORY_HOTPLUG_BLOCK_SIZE_MIB {
        Err(HotplugConfigError::BlockTooSmall)
    } else if !block_size_mib.is_power_of_two() {
        Err(HotplugConfigError::BlockNotPowerOfTwo)
    } else if slot_size_mib < DEFAULT_MEMORY_HOTPLUG_SLOT_SIZE_MIB {
        Err(HotplugConfigError::SlotTooSmall)
    } else if !slot_size_mib.is_multiple_of(block_size_mib) {
        Err(HotplugConfigError::SlotNotMultipleOfBlock)
    } else if total_size_mib < slot_size_mib {
        Err(HotplugConfigError::TotalTooSmall)
    } else if !total_size_mib.is_multiple_of(slot_size_mib) {
        Err(HotplugConfigError::TotalNotMultipleOfSlot)
    } else {
        Ok(())
    }
}
