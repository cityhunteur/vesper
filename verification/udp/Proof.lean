module
prelude
public import Expected
import Anneal.MirSymExec

namespace Proof
open Trusted.MirAst Trusted.MirSemantics Anneal.MirWp Anneal.MirSymExec Anneal.MirTotal

private def inputs : List SymVal :=
  [.scalar (.var 0 .i8 false), .scalar (.var 1 .i16 false)]

private def decision : SymBool :=
  .bin .bitOr
    (.bin .bitAnd
      (.cmp .eq (.var 0 .i8 false) (.lit ⟨.i8, false, 0⟩))
      (.cmp .le (.var 1 .i16 false) (.lit ⟨.i16, false, 65507⟩)))
    (.bin .bitAnd
      (.cmp .eq (.var 0 .i8 false) (.lit ⟨.i8, false, 1⟩))
      (.cmp .eq (.var 1 .i16 false) (.lit ⟨.i16, false, 0⟩)))

-- Kernel reduction must recover this exact expression from the captured MIR.
private theorem execute :
    symRunSteps Captured.body_0 64 (symEntry Captured.body_0 inputs) =
      .ret (.bool decision) := rfl

private def env (k n : BitVec 128) : SymEnv
  | 0 => .scalar ⟨.i8, false, k⟩
  | _ => .scalar ⟨.i16, false, n⟩

private theorem correct : Spec.headerContract Captured.program := by
  intro k n hk hn
  have tk : truncateBitsComp .i8 k = k := (truncateBitsComp_eq _ _).trans hk
  have tn : truncateBitsComp .i16 n = n := (truncateBitsComp_eq _ _).trans hn
  have args : inputs.map (SymVal.eval (env k n)) =
      [.scalar ⟨.i8, false, k⟩, .scalar ⟨.i16, false, n⟩] := by
    dsimp only [List.map, inputs, SymVal.eval, SymScalar.eval, env]
    rw [tk, tn]
  have valid : ValidEntryArgs Captured.body_0 (inputs.map (SymVal.eval (env k n))) := by
    rw [args]
    change checkArgsMatch _ [.int .i8 false, .int .i16 false] = true
    refine checkArgsMatch_cons_iff.mpr ⟨_, _, rfl, checkVal_int_iff.mpr ⟨k, rfl, hk⟩, ?_⟩
    exact checkArgsMatch_cons_iff.mpr ⟨_, [], rfl, checkVal_int_iff.mpr ⟨n, rfl, hn⟩, rfl⟩
  have result : (SymVal.bool decision).eval (env k n) =
      .bool (Spec.admits k.toNat n.toNat) := by
    change Val.bool (Spec.admits
      (truncateBitsComp .i8 (truncateBitsComp .i8 k)).toNat
      (truncateBitsComp .i16 (truncateBitsComp .i16 n)).toNat) = _
    rw [tk, tk, tn, tn]
  have run := symRunSteps_entry_behavior (p := Captured.program) (defId := 0)
    rfl rfl (env k n) valid execute
  rw [args, result] at run
  exact ⟨run.2.2.2.2, run.2.2.2.1, run.2.2.1⟩

public theorem verify : Expected.claim := by
  refine ⟨rfl, rfl, rfl, rfl, rfl, rfl, ?_, correct⟩
  intro id body found
  cases id with
  | succ id => cases found
  | zero =>
    have same : Captured.body_0 = body := Option.some.inj found
    subst body
    refine ⟨found, rfl, ?_⟩
    intro args valid _
    change checkArgsMatch args [.int .i8 false, .int .i16 false] = true at valid
    have ⟨a, rest, ha, va, vr⟩ := checkArgsMatch_cons_iff.mp valid
    have ⟨b, last, hb, vb, vl⟩ := checkArgsMatch_cons_iff.mp vr
    have ⟨k, ka, hk⟩ := checkVal_int_iff.mp va
    have ⟨n, nb, hn⟩ := checkVal_int_iff.mp vb
    rw [ha, hb, checkArgsMatch_nil_iff.mp vl, ka, nb]
    exact (correct k n hk hn).1.1

end Proof
