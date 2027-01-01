-- Existing reservations lack a verified remote head. Never infer it from a branch.
ALTER TABLE draft_intents ADD COLUMN receipt_target jsonb,
 ADD COLUMN next_check timestamptz;
CREATE INDEX draft_receipt_due ON draft_intents(next_check) WHERE next_check IS NOT NULL;
