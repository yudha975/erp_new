-- 0014_prospect_deal: a prospect whose area finally gets covered is a won lead.
--
-- Prospects are kept while the network expands, so they need one terminal state
-- that means "this one is done" — otherwise a converted lead keeps sitting in the
-- open list forever. 'deal' is that state; it is set when the sales order parked
-- as a prospect is re-checked as covered (or converted directly).

ALTER TABLE prospects DROP CONSTRAINT IF EXISTS prospects_follow_up_check;

ALTER TABLE prospects ADD CONSTRAINT prospects_follow_up_check
    CHECK (follow_up IN ('baru', 'dihubungi', 'tertarik', 'batal', 'deal'));
