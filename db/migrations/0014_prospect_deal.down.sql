-- 0014_prospect_deal (down): back to the four working states.

UPDATE prospects SET follow_up = 'tertarik' WHERE follow_up = 'deal';

ALTER TABLE prospects DROP CONSTRAINT IF EXISTS prospects_follow_up_check;

ALTER TABLE prospects ADD CONSTRAINT prospects_follow_up_check
    CHECK (follow_up IN ('baru', 'dihubungi', 'tertarik', 'batal'));
