-- Expand only. Legacy rows and writers continue to use NULL tenant_id.
ALTER TABLE work_schedules
    ADD COLUMN tenant_id bigint,
    ADD CONSTRAINT uq_work_schedules_tenant_id_user UNIQUE (tenant_id, id, user_id),
    ADD CONSTRAINT fk_work_schedules_tenant_user
        FOREIGN KEY (tenant_id, user_id) REFERENCES sys_users (tenant_id, id) ON DELETE RESTRICT;

ALTER TABLE work_schedule_notifications
    ADD COLUMN tenant_id bigint,
    ADD CONSTRAINT fk_work_schedule_notifications_tenant_parent
        FOREIGN KEY (tenant_id, schedule_id, user_id)
        REFERENCES work_schedules (tenant_id, id, user_id) ON DELETE RESTRICT;
