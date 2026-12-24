package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/customers"
	"axerp/internal/modules/notify"
	"axerp/internal/modules/settings"
	"axerp/internal/modules/tickets"
	"axerp/internal/platform/pagination"
	"axerp/web/views"
)

// TicketsList is the helpdesk queue (GET /tickets).
func (a *App) TicketsList(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	filter := tickets.Filter{
		Search:        strings.TrimSpace(r.URL.Query().Get("q")),
		Status:        r.URL.Query().Get("status"),
		Type:          r.URL.Query().Get("type"),
		Priority:      r.URL.Query().Get("priority"),
		UnclaimedOnly: r.URL.Query().Get("unclaimed") == "1",
	}
	if r.URL.Query().Get("mine") == "1" {
		filter.MineUserID = principal.UserID
	}
	if customerID := parseInt64(r.URL.Query().Get("customer")); customerID > 0 {
		filter.CustomerID = customerID
	}

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Tickets.Count(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("tickets: count", "err", err)
	}
	pager := pagination.New(page, perPage, total)

	list, err := a.Tickets.List(r.Context(), principal.TenantID, filter, pager.Limit(), pager.Offset())
	if err != nil {
		slog.Error("tickets: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar tiket.")
		return
	}
	stats, err := a.Tickets.Stats(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("tickets: stats", "err", err)
	}

	a.render(w, r, http.StatusOK, views.TicketsPage(a.page(r, "Tiket", "/tickets"), views.TicketsPageData{
		Tickets:   list,
		Filter:    filter,
		Stats:     stats,
		Pager:     pager,
		Query:     r.URL.Query(),
		CanManage: principal.Permissions.Has("tkt.ticket.manage"),
		CanClaim:  principal.Permissions.Has("tkt.ticket.claim"),
		MineOnly:  filter.MineUserID > 0,
	}))
}

// TicketNew renders the create form (GET /tickets/new).
func (a *App) TicketNew(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	// Optional pre-selected customer (used by the customer page and tests).
	var selected *customers.Customer
	if id := parseInt64(r.URL.Query().Get("customer")); id > 0 {
		if c, err := a.Customers.GetCustomer(r.Context(), principal.TenantID, id); err == nil {
			selected = &c
		}
	}
	a.render(w, r, http.StatusOK, views.TicketFormPage(a.page(r, "Tiket Baru", "/tickets"), selected))
}

// TicketCreate opens a ticket (POST /tickets).
func (a *App) TicketCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	customerID := parseInt64(r.FormValue("customer_id"))

	if customerID == 0 || title == "" {
		a.flash(r, "danger", "Pelanggan dan judul keluhan wajib diisi.")
		http.Redirect(w, r, "/tickets/new", http.StatusSeeOther)
		return
	}

	fileID, err := a.saveAttachment(r, principal, "ticket_photo")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, "/tickets/new", http.StatusSeeOther)
		return
	}

	id, err := a.Tickets.Create(r.Context(), principal.TenantID, a.ticketsActor(r), tickets.CreateInput{
		Type:        normalizeChoice(r.FormValue("type"), []string{"perbaikan", "psb", "lainnya"}, "perbaikan"),
		CustomerID:  &customerID,
		Title:       title,
		Description: strings.TrimSpace(r.FormValue("description")),
		Priority:    normalizeChoice(r.FormValue("priority"), []string{"low", "normal", "high", "urgent"}, "normal"),
	})
	if err != nil {
		slog.Error("tickets: create", "err", err)
		a.flash(r, "danger", "Gagal membuat tiket.")
		http.Redirect(w, r, "/tickets/new", http.StatusSeeOther)
		return
	}

	if fileID != nil {
		if err := a.Tickets.Comment(r.Context(), principal.TenantID, id, a.ticketsActor(r), "Foto saat pelaporan", fileID); err != nil {
			slog.Error("tickets: attach photo", "err", err)
		}
	}

	a.flash(r, "success", "Tiket dibuat. Notifikasi WhatsApp masuk ke antrean bila gateway aktif.")
	http.Redirect(w, r, "/tickets/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// TicketDetail shows a ticket with its timeline (GET /tickets/{id}).
func (a *App) TicketDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Tiket tidak ditemukan.")
		return
	}

	ticket, err := a.Tickets.Get(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, tickets.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Tiket tidak ditemukan.")
		return
	}
	timeline, err := a.Tickets.Timeline(r.Context(), principal.TenantID, id)
	if err != nil {
		slog.Error("tickets: timeline", "err", err)
	}

	a.render(w, r, http.StatusOK, views.TicketDetailPage(
		a.page(r, ticket.Number, "/tickets"), ticket, timeline, views.TicketActions{
			CanClaim:  principal.Permissions.Has("tkt.ticket.claim"),
			CanManage: principal.Permissions.Has("tkt.ticket.manage"),
			IsMine:    ticket.ClaimedBy != nil && *ticket.ClaimedBy == principal.UserID,
		}))
}

// TicketClaim lets a technician take a ticket (POST /tickets/{id}/claim).
func (a *App) TicketClaim(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	target := "/tickets/" + strconv.FormatInt(id, 10)

	switch err := a.Tickets.Claim(r.Context(), principal.TenantID, id, a.ticketsActor(r)); {
	case err == nil:
		a.flash(r, "success", "Tiket diklaim. Silakan menuju lokasi pelanggan.")
	case errors.Is(err, tickets.ErrAlreadyClaimed):
		a.flash(r, "warning", "Tiket ini sudah diklaim teknisi lain.")
	case errors.Is(err, tickets.ErrNotOpen):
		a.flash(r, "warning", "Tiket sudah selesai atau dibatalkan.")
	default:
		slog.Error("tickets: claim", "err", err)
		a.flash(r, "danger", "Gagal mengklaim tiket.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// TicketDone closes a ticket with a resolution note, photo and optional fee
// (POST /tickets/{id}/done).
func (a *App) TicketDone(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/tickets/" + strconv.FormatInt(id, 10)
	note := strings.TrimSpace(r.FormValue("resolution_note"))
	if note == "" {
		a.flash(r, "danger", "Keterangan penyelesaian wajib diisi.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	fileID, err := a.saveAttachment(r, principal, "ticket_photo")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	switch err := a.Tickets.Complete(r.Context(), principal.TenantID, id, a.ticketsActor(r), note,
		parseInt64(r.FormValue("fee_amount")), fileID); {
	case err == nil:
		a.flash(r, "success", "Tiket selesai. Notifikasi dikirim ke grup.")
	case errors.Is(err, tickets.ErrNotOpen):
		a.flash(r, "warning", "Tiket ini sudah selesai.")
	default:
		slog.Error("tickets: complete", "err", err)
		a.flash(r, "danger", "Gagal menyelesaikan tiket.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// TicketCancel closes a ticket without work (POST /tickets/{id}/cancel).
func (a *App) TicketCancel(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/tickets/" + strconv.FormatInt(id, 10)
	note := strings.TrimSpace(r.FormValue("note"))
	if note == "" {
		a.flash(r, "danger", "Alasan pembatalan wajib diisi.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.Tickets.Cancel(r.Context(), principal.TenantID, id, a.ticketsActor(r), note); err != nil {
		a.flash(r, "danger", "Gagal membatalkan tiket.")
	} else {
		a.flash(r, "warning", "Tiket dibatalkan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// TicketComment adds a note or photo to the timeline (POST /tickets/{id}/comment).
func (a *App) TicketComment(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	fileID, err := a.saveAttachment(r, principal, "ticket_photo")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, "/tickets/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}

	if err := a.Tickets.Comment(r.Context(), principal.TenantID, id, a.ticketsActor(r),
		strings.TrimSpace(r.FormValue("note")), fileID); err != nil {
		slog.Error("tickets: comment", "err", err)
		a.flash(r, "danger", "Gagal menambah catatan.")
	}
	http.Redirect(w, r, "/tickets/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// ---------------------------------------------------------------- WhatsApp panel

// WhatsAppPanel is the gateway page: connection, config and queue
// (GET /settings/whatsapp). Templates and the delivery log have their own pages.
func (a *App) WhatsAppPanel(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	cfg, err := a.Settings.Load(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("wa panel: settings", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat pengaturan WhatsApp.")
		return
	}
	queued, failed, err := a.Notify.QueueStats(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("wa panel: stats", "err", err)
	}

	// Connection state is best-effort: an unreachable gateway must not break the page.
	state := ""
	if cfg.WhatsApp.Enabled && cfg.WhatsApp.BaseURL != "" {
		if provider, _, err := a.Notify.ProviderFor(r.Context(), principal.TenantID); err == nil {
			if s, err := provider.ConnectionState(r.Context()); err == nil {
				state = s
			} else {
				state = "tidak terjangkau"
			}
		}
	}

	a.render(w, r, http.StatusOK, views.WhatsAppGatewayPage(
		a.page(r, "WhatsApp", "/settings/whatsapp"), views.WhatsAppPanelData{
			Config:     cfg.WhatsApp,
			Queued:     queued,
			Failed:     failed,
			State:      state,
			CanWrite:   principal.Permissions.Has("sys.settings.write"),
			Recipients: notify.Recipients(cfg.WhatsApp, "both"),
		}))
}

// WhatsAppTemplatesPage is the template editor (GET /settings/whatsapp/templates).
func (a *App) WhatsAppTemplatesPage(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	templates, err := a.Notify.ListTemplates(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("wa templates: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat template.")
		return
	}
	a.render(w, r, http.StatusOK, views.WhatsAppTemplatesPage(
		a.page(r, "Template WhatsApp", "/settings/whatsapp"), templates,
		principal.Permissions.Has("sys.settings.write")))
}

// WhatsAppLogPage is the delivery log (GET /settings/whatsapp/log).
func (a *App) WhatsAppLogPage(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	// No pager on this page (batch 3 dropped), so the log is not sliced.
	logRows, err := a.Notify.ListLog(r.Context(), principal.TenantID, 0, 0)
	if err != nil {
		slog.Error("wa log: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat log pengiriman.")
		return
	}
	queued, failed, err := a.Notify.QueueStats(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("wa log: stats", "err", err)
	}

	a.render(w, r, http.StatusOK, views.WhatsAppLogPage(
		a.page(r, "Log WhatsApp", "/settings/whatsapp"), logRows, queued, failed,
		principal.Permissions.Has("sys.settings.write")))
}

// WhatsAppConfigSave stores the gateway settings (POST /settings/whatsapp/config).
func (a *App) WhatsAppConfigSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	ctx, cancel := contextWithTimeout(r.Context())
	defer cancel()

	value := settings.WhatsApp{
		Enabled:     r.FormValue("enabled") != "",
		BaseURL:     strings.TrimSpace(r.FormValue("base_url")),
		Instance:    strings.TrimSpace(r.FormValue("instance")),
		APIKey:      strings.TrimSpace(r.FormValue("api_key")),
		GroupIDs:    strings.TrimSpace(r.FormValue("group_ids")),
		AdminNumber: strings.TrimSpace(r.FormValue("admin_number")),
	}

	if err := a.Settings.SaveSection(ctx, principal.TenantID, settings.KeyWhatsApp, value, a.settingsActor(r)); err != nil {
		slog.Error("wa config: save", "err", err)
		a.flash(r, "danger", "Gagal menyimpan pengaturan WhatsApp.")
	} else {
		a.flash(r, "success", "Pengaturan WhatsApp disimpan.")
	}
	http.Redirect(w, r, "/settings/whatsapp", http.StatusSeeOther)
}

// WhatsAppTemplateSave stores an edited template (POST /settings/whatsapp/templates).
func (a *App) WhatsAppTemplateSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	key := strings.TrimSpace(r.FormValue("key"))
	name := strings.TrimSpace(r.FormValue("name"))
	body := strings.TrimSpace(r.FormValue("body"))
	if key == "" || body == "" {
		a.flash(r, "danger", "Nama dan isi template wajib diisi.")
		http.Redirect(w, r, "/settings/whatsapp", http.StatusSeeOther)
		return
	}

	switch err := a.Notify.SaveTemplate(r.Context(), principal.TenantID, a.notifyActor(r), notify.Template{
		Key:        key,
		Name:       name,
		Body:       body,
		TargetMode: normalizeChoice(r.FormValue("target_mode"), []string{"group", "personal", "both"}, "group"),
		Active:     r.FormValue("active") != "",
	}); {
	case err == nil:
		a.flash(r, "success", "Template WhatsApp disimpan.")
	case errors.Is(err, notify.ErrNoTemplate):
		a.flash(r, "danger", "Template tidak ditemukan.")
	default:
		slog.Error("wa panel: save template", "err", err)
		a.flash(r, "danger", "Gagal menyimpan template.")
	}
	http.Redirect(w, r, "/settings/whatsapp", http.StatusSeeOther)
}

// WhatsAppTest sends a test message (POST /settings/whatsapp/test).
func (a *App) WhatsAppTest(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	message := strings.TrimSpace(r.FormValue("message"))
	if message == "" {
		message = "Tes koneksi AXERP — " + principal.Name
	}

	switch result, err := a.Notify.SendTest(r.Context(), principal.TenantID, message); {
	case err == nil:
		a.flash(r, "success", result)
	default:
		a.flash(r, "danger", "Tes gagal: "+err.Error())
	}
	http.Redirect(w, r, "/settings/whatsapp", http.StatusSeeOther)
}

// WhatsAppProcess drains the outbox now (POST /settings/whatsapp/process).
func (a *App) WhatsAppProcess(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	sent, failed, err := a.Notify.ProcessTenant(r.Context(), principal.TenantID, 50)
	switch {
	case err == nil:
		a.flash(r, "success", strconv.Itoa(sent)+" pesan terkirim, "+strconv.Itoa(failed)+" gagal (akan dicoba ulang).")
	default:
		a.flash(r, "danger", "Gagal memproses antrean: "+err.Error())
	}
	http.Redirect(w, r, "/settings/whatsapp", http.StatusSeeOther)
}

// ---------------------------------------------------------------- helpers

func (a *App) ticketsActor(r *http.Request) tickets.ActorInfo {
	info := a.actor(r)
	return tickets.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}

func (a *App) notifyActor(r *http.Request) notify.ActorInfo {
	info := a.actor(r)
	return notify.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}
