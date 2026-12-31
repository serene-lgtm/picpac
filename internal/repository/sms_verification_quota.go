package repository

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	"pack_mate/internal/domain"
)

// SMSVerificationQuotaRepository atomically reserves and settles checks per phone.
type SMSVerificationQuotaRepository interface {
	TryReserve(context.Context, string, bson.ObjectID, domain.SMSVerificationPolicy) (domain.SMSVerificationDecision, error)
	// Finalize returns false for a missing, expired or previously settled reservation.
	Finalize(context.Context, domain.SMSVerificationReservation, domain.SMSVerificationOutcome, domain.SMSVerificationPolicy) (bool, error)
}
