-- Expand only. The protected command owns target binding, locks and transaction.
ALTER TABLE gva_announcements_info
    ADD COLUMN tenant_id bigint,
    ADD COLUMN department_id bigint,
    ADD COLUMN created_by bigint,
    ADD CONSTRAINT fk_gva_announcements_tenant_department
        FOREIGN KEY (tenant_id, department_id) REFERENCES sys_departments (tenant_id, id)
        MATCH FULL ON DELETE RESTRICT ON UPDATE NO ACTION,
    ADD CONSTRAINT fk_gva_announcements_tenant_creator
        FOREIGN KEY (tenant_id, created_by) REFERENCES sys_users (tenant_id, id)
        MATCH SIMPLE ON DELETE RESTRICT ON UPDATE NO ACTION,
    ADD CONSTRAINT ck_gva_announcements_creator_tenant
        CHECK (created_by IS NULL OR tenant_id IS NOT NULL);
CREATE UNIQUE INDEX uq_gva_announcements_tenant_id ON gva_announcements_info (tenant_id, id);
CREATE INDEX idx_gva_announcements_tenant_department_id ON gva_announcements_info (tenant_id, department_id, id);
ALTER TABLE gva_announcement_reads
    ADD COLUMN tenant_id bigint,
    ADD CONSTRAINT fk_gva_announcement_reads_tenant_announcement
        FOREIGN KEY (tenant_id, announcement_id) REFERENCES gva_announcements_info (tenant_id, id)
        MATCH SIMPLE ON DELETE RESTRICT ON UPDATE NO ACTION,
    ADD CONSTRAINT fk_gva_announcement_reads_tenant_user
        FOREIGN KEY (tenant_id, user_id) REFERENCES sys_users (tenant_id, id)
        MATCH SIMPLE ON DELETE RESTRICT ON UPDATE NO ACTION;
CREATE INDEX idx_gva_announcement_reads_tenant_user_announcement ON gva_announcement_reads (tenant_id, user_id, announcement_id);
CREATE INDEX idx_gva_announcement_reads_tenant_announcement ON gva_announcement_reads (tenant_id, announcement_id);
