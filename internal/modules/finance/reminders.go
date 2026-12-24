package finance

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"
)

// RemindBills enqueues the bill reminders that are due: a heads-up remind_days
// before the due date and one on the day itself. Every tenant is walked
// separately so Row-Level Security stays enforced, and bill_reminders makes a
// repeated run harmless.
func (s *Store) RemindBills(ctx context.Context) (int, error) {
	if s.Notify == nil {
		return 0, nil
	}

	rows, err := s.DB.Pool.Query(ctx, `SELECT id FROM tenants WHERE status = 'active' ORDER BY id`)
	if err != nil {
		return 0, err
	}
	var tenantIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		tenantIDs = append(tenantIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	today := nowJakarta()
	queued := 0
	for _, tenantID := range tenantIDs {
		reminders, err := s.PendingReminders(ctx, tenantID, today)
		if err != nil {
			slog.Error("finance: pending reminders", "tenant", tenantID, "err", err)
			continue
		}

		for _, reminder := range reminders {
			key := "bill_upcoming"
			if reminder.Kind == "due" {
				key = "bill_due"
			}

			vars := map[string]string{
				"bill":      reminder.Bill.Name,
				"vendor":    reminder.Bill.Vendor,
				"amount":    rupiah(reminder.Bill.Amount),
				"due_date":  reminder.DueDate.Format("02 Jan 2006"),
				"days_left": strconv.Itoa(reminder.DaysUntil),
			}
			count, err := s.Notify.Enqueue(ctx, tenantID, key, vars, nil)
			if err != nil {
				slog.Error("finance: enqueue reminder", "bill", reminder.Bill.Name, "err", err)
				continue
			}
			if count == 0 {
				// Gateway off or no recipients: leave it unmarked so it can go out
				// once WhatsApp is configured, instead of silently dropping it.
				continue
			}

			if err := s.MarkReminder(ctx, tenantID, reminder.Bill.ID, reminder.PeriodStart, reminder.Kind); err != nil {
				slog.Error("finance: mark reminder", "bill", reminder.Bill.Name, "err", err)
				continue
			}
			queued += count
		}
	}
	return queued, nil
}

// ReminderSummary describes the reminder state for a bill, used in logs and tests.
func (r Reminder) Summary() string {
	return fmt.Sprintf("%s period %s (%s)", r.Bill.Name, r.PeriodStart.Format("2006-01"), r.Kind)
}

// nowJakarta keeps the worker and the pages on the same clock.
func nowJakarta() time.Time {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		loc = time.FixedZone("WIB", 7*3600)
	}
	return time.Now().In(loc)
}
