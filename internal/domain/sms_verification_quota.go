package domain

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// SMSVerificationPolicy bounds failed and outstanding checks for one phone.
type SMSVerificationPolicy struct {
	MaxFailedAttempts  int
	Window             time.Duration
	ReservationTimeout time.Duration
}

// SMSVerificationReservation identifies a single in-flight verification.
type SMSVerificationReservation struct {
	PhoneHash     string
	ReservationID bson.ObjectID
	ExpiresAt     time.Time
}

// SMSVerificationDecision returns either a reservation or the estimated wait.
type SMSVerificationDecision struct {
	Allowed     bool
	Reservation SMSVerificationReservation
	RetryAfter  time.Duration
}

// SMSVerificationOutcome determines how to settle a reservation.
type SMSVerificationOutcome uint8

const (
	SMSVerificationSuccess SMSVerificationOutcome = iota + 1
	SMSVerificationFailure
	SMSVerificationUnavailable
)
