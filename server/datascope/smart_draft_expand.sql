-- Expand-only preparation. The explicit CLI owns target verification, locking,
-- and the transaction; ordinary startup never executes this migration.
ALTER TABLE smart_drafts
    ADD COLUMN tenant_id bigint,
    ADD CONSTRAINT fk_smart_drafts_tenant_user
        FOREIGN KEY (tenant_id, user_id) REFERENCES sys_users (tenant_id, id)
        MATCH SIMPLE ON DELETE RESTRICT;
CREATE INDEX idx_smart_drafts_tenant_user_id ON smart_drafts (tenant_id, user_id, id);
