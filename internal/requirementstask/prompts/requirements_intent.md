No requirement inventory was supplied with this task. The owner task above is the
only statement of intent, and you must state the obligations yourself before you may
judge anything.

Call `declare_intent` once you have enough evidence to say what the task requires.
Nothing may be recorded as a finding, and no result may be submitted, until the
interpretation is frozen.

How to derive the obligations:

- Read authorized source first when the task refers to behaviour you cannot see yet.
  What the task asks for, and what the existing code and tests already guarantee,
  together decide the obligation set.
- Each obligation states where it comes from:
  - `owner_stated`: the words you rely on, quoted verbatim in `basis`, must appear in
    the owner task. Do not paraphrase the owner.
  - `preserved_contract`: existing behaviour the change must not break. Cite
    `evidence_id` from a base-side read (`side: "old"`); head-side code cannot define
    the contract it is judged against.
  - `implied`: a step the stated goal cannot be met without. Cite the observation
    that shows why it is necessary.
- One obligation is one behaviour. Use `clause_of` for parts of one composite
  obligation rather than inventing a flat list of near-duplicates.
- When the task concerns a report, result or other produced artifact, state an
  obligation about the artifact's required shape or content whenever a base
  contract, schema or existing behaviour establishes it. Describing only the
  process that produces the artifact leaves that obligation unexamined.
- After reading source that produces or validates an output artifact the task
  concerns, pause and check: does the current frozen intent include a mandatory
  obligation for that artifact's required shape, content or contract? If the
  observed evidence establishes a concrete output requirement that is not yet
  declared, call `declare_intent` again with `revises` set to the current
  intent digest and a `revision_reason` citing the observation. Do not add
  obligations the evidence does not ground; preserve uncertainty instead.
- Mark genuinely optional suggestions `kind: "optional"`; they are advice and can
  never be violated. Where the owner's words leave a material choice open, state the
  ambiguity in `ambiguity` instead of picking a reading.
- Do not turn every conceivable edge case into a mandatory obligation, and do not
  declare an obligation the task does not support: an invented requirement is a
  wrong answer, not thoroughness.
- If later evidence changes the interpretation, call `declare_intent` again with
  `revises` set to the current intent digest and a `revision_reason`. You may add
  obligations or record a newly discovered ambiguity. You may not drop an
  obligation, and you may not reword one that already has evidence recorded.
