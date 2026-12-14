package main

// The Gobra contracts below formally verify the ext4 superblock magic/dirty-bit
// predicates and guest mount refusal decision (T-VOL-3).

// ext4SuperblockCheck interprets bytes 0x38, 0x39 (ext4 little-endian magic
// 0xEF53) and 0x60 (s_feature_incompat, bit 0x4 = NEEDS_RECOVERY) from the
// 1024-byte ext4 superblock at byte offset 1024.
//
// @ ensures magicOK == (b38 == 0x53 && b39 == 0xEF)
// @ ensures dirty == ((b60 / 4) % 2 != 0)
// @ decreases
func ext4SuperblockCheck(b38, b39, b60 byte) (magicOK, dirty bool) {
	return b38 == 0x53 && b39 == 0xEF, (b60/4)%2 != 0
}

// volumeMountAllowed returns true iff the ext4 drive has valid magic, matches
// the expected volume label, and is not a dirty read-only mount.
//
// @ ensures ok == (magicOK && labelMatch && !(readOnly && dirty))
// @ decreases
func volumeMountAllowed(magicOK, labelMatch, readOnly, dirty bool) (ok bool) {
	if !magicOK || !labelMatch {
		return false
	}
	if readOnly && dirty {
		return false
	}
	return true
}
