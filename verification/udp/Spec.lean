module
prelude
public import Trusted.MirSemantics

@[expose] public section

namespace Spec
open Trusted.MirAst Trusted.MirSemantics

-- Section 4.2 of docs/specs/formal/ports-and-proxy.md, independent of Rust constants.
def admits (kind len : Nat) : Bool :=
  (Nat.beq kind 0 && Nat.ble len 65507) || (Nat.beq kind 1 && Nat.beq len 0)

-- Anneal stores all integer widths in 128 bits. The two equalities select
-- precisely the canonical unsigned 8-bit and 16-bit representations.
noncomputable def headerContract (p : Program) : Prop :=
  ∀ k n : BitVec 128, truncateBits .i8 k = k → truncateBits .i16 n = n →
    let entry := entryProgForBody p 0
    let call : Query := { args := [.scalar ⟨.i8, false, k⟩, .scalar ⟨.i16, false, n⟩] }
    let result : TerminalOut := .returned ⟨.bool (admits k.toNat n.toNat), ⟨[]⟩⟩
    SatisfiesPost entry call (fun out => out = result) ∧
      (¬ Diverges entry call) ∧ Behavior entry call result

noncomputable def specs : Specs := ⟨fun _ _ => True, headerContract⟩
end Spec

end
