-- 0011_tickets: helpdesk tickets and the WhatsApp notification pipeline.
--
-- Notifications are never sent inline from a request handler: every message is
-- written to notification_outbox and a worker delivers it (with retries), so a
-- slow or unreachable WhatsApp gateway can never fail a ticket submission.

CREATE TABLE tickets (
    id                    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id             bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    number                text NOT NULL,
    type                  text NOT NULL DEFAULT 'perbaikan'
                          CHECK (type IN ('perbaikan', 'psb', 'lainnya')),
    customer_id           bigint REFERENCES customers (id) ON DELETE SET NULL,
    title                 text NOT NULL,
    description           text,
    priority              text NOT NULL DEFAULT 'normal'
                          CHECK (priority IN ('low', 'normal', 'high', 'urgent')),
    status                text NOT NULL DEFAULT 'open'
                          CHECK (status IN ('open', 'in_progress', 'done', 'cancelled')),
    -- Snapshot of where the technician has to go: the customer address may
    -- change later and the ticket must keep the details it was raised with.
    customer_name         text NOT NULL DEFAULT '',
    customer_phone        text NOT NULL DEFAULT '',
    customer_address      text NOT NULL DEFAULT '',
    customer_shareloc     text NOT NULL DEFAULT '',
    created_by            bigint REFERENCES users (id) ON DELETE SET NULL,
    claimed_by            bigint REFERENCES users (id) ON DELETE SET NULL,
    claimed_at            timestamptz,
    started_at            timestamptz,
    done_at               timestamptz,
    cancelled_at          timestamptz,
    resolution_note       text,
    fee_amount            numeric(14, 2) NOT NULL DEFAULT 0,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, number)
);
CREATE INDEX tickets_status_idx ON tickets (tenant_id, status, created_at DESC);
CREATE INDEX tickets_customer_idx ON tickets (tenant_id, customer_id);
CREATE INDEX tickets_claimed_idx ON tickets (tenant_id, claimed_by, status);

-- Timeline: status changes, comments and photo evidence.
CREATE TABLE ticket_logs (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    ticket_id  bigint NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    actor_id   bigint REFERENCES users (id) ON DELETE SET NULL,
    actor_name text NOT NULL DEFAULT '',
    action     text NOT NULL,
    note       text,
    file_id    bigint REFERENCES files (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ticket_logs_ticket_idx ON ticket_logs (tenant_id, ticket_id, id);

-- Editable message templates, one row per event.
CREATE TABLE wa_templates (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    key         text NOT NULL,
    name        text NOT NULL,
    body        text NOT NULL,
    -- Who receives it: the technician group, a personal number, or both.
    target_mode text NOT NULL DEFAULT 'group' CHECK (target_mode IN ('group', 'personal', 'both')),
    active      boolean NOT NULL DEFAULT true,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, key)
);

-- Outbox + delivery log in one table: status, attempts and the provider message
-- id are what the "Log WhatsApp" page shows.
CREATE TABLE notification_outbox (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id       bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    channel         text NOT NULL DEFAULT 'whatsapp',
    template_key    text NOT NULL DEFAULT '',
    recipient       text NOT NULL,
    target_mode     text NOT NULL DEFAULT 'group',
    body            text NOT NULL,
    payload         jsonb NOT NULL DEFAULT '{}'::jsonb,
    status          text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'sent', 'failed')),
    attempts        int NOT NULL DEFAULT 0,
    last_error      text,
    provider_msg_id text,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    sent_at         timestamptz,
    created_by      bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notification_outbox_queue_idx ON notification_outbox (status, next_attempt_at) WHERE status = 'queued';
CREATE INDEX notification_outbox_recent_idx ON notification_outbox (tenant_id, created_at DESC);

-- ------------------------------------------------------------------ RLS
CREATE POLICY tickets_tenant ON tickets
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY ticket_logs_tenant ON ticket_logs
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY wa_templates_tenant ON wa_templates
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY notification_outbox_tenant ON notification_outbox
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE tickets              ENABLE ROW LEVEL SECURITY;
ALTER TABLE ticket_logs          ENABLE ROW LEVEL SECURITY;
ALTER TABLE wa_templates         ENABLE ROW LEVEL SECURITY;
ALTER TABLE notification_outbox  ENABLE ROW LEVEL SECURITY;

-- ------------------------------------------------------------------ grants
GRANT SELECT, INSERT, UPDATE, DELETE ON
    tickets, ticket_logs, wa_templates, notification_outbox TO erp_app;

-- Ticket numbering for this tenant.
INSERT INTO number_sequences (tenant_id, code, prefix, padding, reset_yearly)
SELECT t.id, 'ticket', 'TKT', 6, true FROM tenants t
ON CONFLICT (tenant_id, code) DO NOTHING;
