package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"theblinksframe-backend/internal/models"
)

var (
	// ErrWrongPassword means the current password given to ChangePassword is not right.
	ErrWrongPassword = errors.New("current password is not right")
	// ErrNoSuchStaff means no staff account has that phone number or email.
	ErrNoSuchStaff = errors.New("no staff account with that login")
)

// ChangePassword sets a new password for a logged-in staff member who knows the current one,
// then logs out every device (see setPassword).
//
// Checking the current password matters even though the caller is logged in: someone at an
// unlocked computer, or with a stolen session cookie, must not be able to take the account
// over for good by changing the password.
func (s *Service) ChangePassword(ctx context.Context, staffID uuid.UUID, current, next string) error {
	if err := CheckNewPassword(next); err != nil {
		return err
	}
	var staff models.StaffUser
	if err := s.db.WithContext(ctx).Take(&staff, "id = ?", staffID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrSessionInvalid
		}
		return fmt.Errorf("find staff: %w", err)
	}
	if !passwordMatches(staff.PasswordHash, current) {
		return ErrWrongPassword
	}
	if next == current {
		return &PasswordError{Code: "PASSWORD_UNCHANGED", Message: "The new password is the same as the current one."}
	}
	changed, err := s.setPassword(ctx, staff.ID, staff.PasswordHash, next)
	if err != nil {
		return err
	}
	if !changed {
		// The password changed between our check and the update (another tab, or a reset
		// on the server), so the current password we checked is no longer the current one.
		return ErrWrongPassword
	}
	s.log.InfoContext(ctx, "staff changed their password; every session ended", slog.String("staffId", staff.ID.String()))
	return nil
}

// FindStaff returns the staff account for a phone number (any accepted form) or email.
func (s *Service) FindStaff(ctx context.Context, login string) (models.StaffUser, error) {
	staff, found, err := s.findByLogin(ctx, NormaliseLogin(login))
	if err != nil {
		return models.StaffUser{}, err
	}
	if !found {
		return models.StaffUser{}, ErrNoSuchStaff
	}
	return staff, nil
}

// ResetPassword sets a new password without knowing the old one, and logs out every device.
// Only the `api reset-password` command calls it, run by someone with shell access to the
// server (deploy/README.md); there is no HTTP route to it.
func (s *Service) ResetPassword(ctx context.Context, staffID uuid.UUID, next string) error {
	if err := CheckNewPassword(next); err != nil {
		return err
	}
	changed, err := s.setPassword(ctx, staffID, "", next)
	if err != nil {
		return err
	}
	if !changed {
		return ErrNoSuchStaff
	}
	return nil
}

// setPassword stores a new password hash, bumps token_version so that every access token
// stops working at once, and revokes every session so that no refresh token can start a new
// one. Someone who stole a session is locked out along with the owner's other devices.
//
// With onlyIfHash set, the update happens only if the stored hash is still that one, so two
// changes racing each other cannot both win. It reports whether a row was updated.
func (s *Service) setPassword(ctx context.Context, staffID uuid.UUID, onlyIfHash, next string) (bool, error) {
	hash, err := HashPassword(next)
	if err != nil {
		return false, err
	}
	now := s.now()
	changed := false
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&models.StaffUser{}).Where("id = ?", staffID)
		if onlyIfHash != "" {
			q = q.Where("password_hash = ?", onlyIfHash)
		}
		res := q.Updates(map[string]any{
			"password_hash": hash,
			"token_version": gorm.Expr("token_version + 1"),
		})
		if res.Error != nil {
			return fmt.Errorf("update password: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return nil
		}
		changed = true
		err := tx.Model(&models.AuthSession{}).
			Where("staff_user_id = ? AND revoked_at IS NULL", staffID).
			Updates(map[string]any{"revoked_at": now, "revoke_reason": models.RevokePasswordChange}).Error
		if err != nil {
			return fmt.Errorf("revoke sessions: %w", err)
		}
		return nil
	})
	return changed, err
}
