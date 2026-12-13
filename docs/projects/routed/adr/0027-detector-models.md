# ADR-0027: Dedicated PII and injection detector models

## Status

Accepted (2026-12-13). Implements the increment ADR-0016 deferred.

## Context

`RouterProfile.spec.security.piiDetector` and `injectionDetector` have been
part of the CRD since phase 1, but the router accepted and ignored them
(ADR-0016). PII and injection detection came only from `routed-security`'s
regex and checksum heuristics, which cannot find unstructured entities such
as names, addresses or health information, and which only catch injection
phrasings they know.

Detector models are usually exported from Hugging Face token-classification
and sequence-classification models. Those exports share a convention: an
output named `logits`, a separate `tokenizer.json`, and labels in the model
config (`id2label`).

## Decision

### CRD

`security.piiDetector` and `security.injectionDetector` become a
`DetectorSpec`, a superset of the previous `ArtifactRef`, so existing
objects stay valid:

- `type`, `uri` as before
- `tokenizerUri`: the Hugging Face `tokenizer.json` (same URI forms and
  digest rules as every artifact, ADR-0016/0019/0022)
- `labels`: the model's output classes in index order (`id2label`)
- `maxSequenceLength` (default 512, 8 to 8192): longer texts are split into
  windows of this many tokens, so the whole text is scanned and the model
  never sees a sequence longer than it was trained for. Windows are cut on
  token boundaries of the whole text, overlap by an eighth so an entity on a
  boundary is seen whole once, and are encoded with the tokenizer's own
  special tokens. Windowing does not rely on the tokenizer's overflow
  support, which some exports lack.

A detector is loaded only when `type: onnx`, `uri` and `tokenizerUri` are
set (and, for the PII detector, `labels`). An `onnx` detector without a
tokenizer, as the previous sample showed, compiles with a warning and stays
unused: objects that were accepted before keep working instead of turning
into a startup failure on upgrade. `type: http` is not supported for
detectors and is ignored with a warning. `heuristic` and `stub` add nothing:
the heuristics always run.

### PII detector contract (token classification)

- Inputs: `input_ids`, `attention_mask` (int64 `[1, seq]`), and
  `token_type_ids` when the model declares it.
- Output: `logits`, f32 `[1, seq, len(labels)]`.
- Labels: `O` for outside, otherwise an entity with an optional BIO/BIOES
  prefix (`B-`, `I-`, `E-`, `S-`, `L-`, `U-`). The entity must be a routeD
  `PiiEntity` (`PERSON`, `EMAIL`, `PHONE`, `IBAN`, `NATIONAL_ID`, `HEALTH`,
  `CREDIT_CARD`, `ADDRESS`), or the label maps explicitly with `=`:
  `B-PER=PERSON`, `B-LOC=ADDRESS`, `B-MISC=O`. A label that names an
  unknown entity without a mapping is a compile error, so a model's classes
  are never silently dropped. Labels that are all `O` are an error too: such
  a detector could never find anything.
- Each token's class is the argmax; its confidence the softmax probability.
  An entity's confidence is the highest over its tokens. Data classes apply
  their `minConfidence` to it as for heuristic findings.

### Injection detector contract (sequence classification)

- Inputs as above.
- Output: either `injection`, f32 `[1]` or `[1, 1]`, already a probability,
  or `logits`, f32 `[1, len(labels)]`, where exactly one label is
  `INJECTION` (case-insensitive) and its softmax probability is the score.
- Applied to the injection texts every classifier uses (ADR-0006: system
  prompt, last user message, tool outputs), each window separately; the
  score is the highest.

### Composition

The detectors wrap whichever classifier the profile configures (heuristic,
ONNX, HTTP). They run after it, on the same texts, inside the same
classifier timeout:

- PII entities are the union of the classifier's and the detector's, each
  with the higher confidence.
- `riskScore` is the maximum of the classifier's score and the detector's.

So a detector can only tighten a decision, as with the ONNX classifier
(ADR-0016). A detector that fails at runtime fails the classification, which
applies the policy's `fallbackDecision` (ADR-0006). A detector that cannot be
loaded (missing `onnx` feature, unresolvable artifact, wrong outputs) keeps
the router unready, as for the classifier.

## Consequences

- Names, addresses and health information can be detected by a model and
  enforced through data classes.
- Windowing bounds sequence length, not latency: every window is one model
  run. `classifier.timeoutMs` must cover the classifier and both detectors.
  Long prompts on CPU may need a higher timeout or a smaller model.
- The default images have no `onnx` feature, so a fully configured detector
  needs an ONNX-enabled image, as `type: onnx` classifiers already do.
- The snapshot gains `piiDetector` / `injectionDetector` entries. They are
  only present when a detector is configured, so existing snapshot hashes do
  not change.
- `routedctl explain` and `simulate` build the same classifier as the
  router, so a profile with detectors needs an ONNX-enabled `routedctl`, or a
  heuristic profile (or `findings.json`) for offline runs, as with
  `type: onnx` classifiers.
- The fixtures (`crates/classify/tests/fixtures/pii.onnx`, `injection.onnx`,
  `injection_prob.onnx`) are generated by
  `trainer/scripts/make_classifier_fixture.py`; CI runs the feature tests
  (`make onnx`).

## Alternatives considered

- Running detectors only with the ONNX classifier: rejected. The detectors
  are most useful next to the cheap heuristic classifier.
- A detector failure degrading to heuristics instead of the fallback
  decision: rejected. A silently missing detector could loosen routing for
  exactly the inputs it exists to catch.
- Truncating long texts instead of windowing: rejected. PII late in a long
  prompt would be missed by the model.
- Free-form label mapping in a separate field: rejected for the inline `=`
  form, which keeps the mapping next to the label it maps.
