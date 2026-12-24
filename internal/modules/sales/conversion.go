package sales

import (
	"context"
	"fmt"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

// ConvertToWorkOrder turns a covered order into a work order. The customer is
// created from the order's draft data when the order was raised before the
// customer existed. Locking the order and the unique index on wo_id make this
// safe to retry: a second attempt reports ErrAlreadyConverted instead of
// creating a second customer or work order.
func (s *Store) ConvertToWorkOrder(ctx context.Context, tenantID, orderID int64, actor ActorInfo) (int64, error) {
	var (
		woID       int64
		woNumber   string
		customerID int64
		created    bool
	)

	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		order, err := scanOrder(q.QueryRow(ctx, orderSelect+` WHERE o.id = $1 FOR UPDATE OF o`, orderID))
		if err != nil {
			return err
		}
		if order.WOID != nil {
			return ErrAlreadyConverted
		}
		// A parked prospect is convertible too: that is the way back once the
		// network finally reaches them. These checks stay in step with CanConvert.
		if order.Status != "pending" && order.Status != "prospek" {
			return ErrNotPending
		}
		if order.CoverageStatus != "covered" {
			return ErrNotCovered
		}

		if order.CustomerID != nil {
			customerID = *order.CustomerID
		} else {
			code, err := nextNumber(ctx, q, tenantID, "customer")
			if err != nil {
				return err
			}
			if err := q.QueryRow(ctx, `
				INSERT INTO customers (tenant_id, code, name, phone, address, package_id, status,
				                       shareloc_url, shareloc_lat, shareloc_lng, installed_at,
				                       with_registration, created_by)
				VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), $6, 'aktif',
				        NULLIF($7, ''), $8, $9, CURRENT_DATE, $11, $10)
				RETURNING id`,
				tenantID, code, order.CustomerName, order.CustomerPhone, order.CustomerAddress,
				order.PackageID, order.SharelocURL, order.SharelocLat, order.SharelocLng, actor.ID,
				order.WithRegistration).Scan(&customerID); err != nil {
				return mapConflict(err)
			}
			// The coverage decision travels with the new customer record.
			if _, err := q.Exec(ctx, `
				INSERT INTO customer_technical (customer_id, tenant_id, coverage_status, coverage_note,
				                                coverage_checked_by, coverage_checked_at)
				VALUES ($1, $2, 'covered', NULLIF($3, ''), $4, now())
				ON CONFLICT (customer_id) DO UPDATE
				SET coverage_status = 'covered', coverage_checked_by = $4, coverage_checked_at = now()`,
				customerID, tenantID, order.CoverageNote, actor.ID); err != nil {
				return err
			}
			created = true
		}

		// The registration marker belongs to the client, and it only ever turns on
		// here: a later order without a signup fee must not erase that they did
		// register once.
		var customerHad bool
		if err := q.QueryRow(ctx, `SELECT with_registration FROM customers WHERE id = $1`, customerID).
			Scan(&customerHad); err != nil {
			return err
		}
		if carry := RegistrationCarry(customerHad, order.WithRegistration); carry != customerHad {
			if _, err := q.Exec(ctx, `
				UPDATE customers SET with_registration = $2, updated_at = now() WHERE id = $1`,
				customerID, carry); err != nil {
				return err
			}
		}

		number, err := nextNumber(ctx, q, tenantID, "work_order")
		if err != nil {
			return err
		}
		woNumber = number

		if err := q.QueryRow(ctx, `
			INSERT INTO work_orders (tenant_id, number, so_id, customer_id, type, status, install_notes, created_by)
			VALUES ($1, $2, $3, $4, 'instalasi', 'pending', NULLIF($5, ''), $6)
			RETURNING id`,
			tenantID, number, order.ID, customerID, order.TechnicianNote, actor.ID).Scan(&woID); err != nil {
			return err
		}

		if _, err := q.Exec(ctx, `
			UPDATE sales_orders
			SET wo_id = $2, customer_id = $3, status = 'aktif', converted_at = now(), updated_at = now()
			WHERE id = $1`, order.ID, woID, customerID); err != nil {
			return err
		}

		if _, err := q.Exec(ctx, `
			INSERT INTO wo_logs (tenant_id, wo_id, actor_id, actor_name, action, note)
			VALUES ($1, $2, $3, $4, 'created', $5)`,
			tenantID, woID, actor.ID, actor.Name,
			fmt.Sprintf("Dibuat dari sales order %s", order.Number)); err != nil {
			return err
		}

		// The lead this order came from is won, so it leaves the open list.
		if order.Status == "prospek" {
			if err := closeProspect(ctx, q, tenantID, order.CustomerName, order.CustomerPhone,
				fmt.Sprintf("Dikonversi menjadi %s.", number)); err != nil {
				return err
			}
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "wo.order.create", EntityType: "work_order", EntityID: fmt.Sprint(woID),
			Summary: fmt.Sprintf("Konversi %s menjadi work order %s (%s)", order.Number, number, order.CustomerName),
			After: map[string]any{
				"work_order": number, "sales_order": order.Number,
				"customer_id": customerID, "customer_created": created,
				"from_prospect": order.Status == "prospek",
				"registration":  order.WithRegistration, "registration_fee": order.RegistrationFee,
			},
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
	if err != nil {
		return 0, err
	}

	// Notification after commit: the mounting job is announced to the group.
	if s.Notify != nil {
		if order, err := s.GetOrder(ctx, tenantID, orderID); err == nil {
			_, _ = s.Notify.Enqueue(ctx, tenantID, "wo_created", map[string]string{
				"number":      woNumber,
				"type":        "Instalasi",
				"package":     order.PackageName,
				"customer":    order.CustomerName,
				"phone":       order.CustomerPhone,
				"address":     order.CustomerAddress,
				"shareloc":    order.SharelocURL,
				"schedule":    "menunggu penjadwalan",
				"technicians": "belum ditugaskan",
				"note":        order.TechnicianNote,
			}, actor.ID)
		}
	}
	return woID, nil
}
