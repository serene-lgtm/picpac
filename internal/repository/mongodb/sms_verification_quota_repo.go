package mongodb

import (
	"context"
	"errors"
	"time"

	"pack_mate/internal/domain"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"
)

const verificationQuotaCollection = "sms_verification_quotas"

type pendingVerification struct {
	ID        bson.ObjectID `json:"reservation_id" bson:"rid"`
	ExpiresAt time.Time     `json:"expires_at" bson:"exp"`
}

type verificationQuotaDocument struct {
	PhoneHash string                `json:"phone_hash" bson:"_id"`
	FailedAt  []time.Time           `json:"failed_at" bson:"fat"`
	Pending   []pendingVerification `json:"pending" bson:"pd"`
	ExpiresAt time.Time             `json:"expires_at" bson:"exp"`
}

// SMSVerificationQuotaRepository stores one rolling window per hashed phone.
type SMSVerificationQuotaRepository struct {
	quotas *mongo.Collection
}

// NewSMSVerificationQuotaRepository binds the verification counters to the database.
func NewSMSVerificationQuotaRepository(db *mongo.Database) *SMSVerificationQuotaRepository {
	return &SMSVerificationQuotaRepository{quotas: db.Collection(verificationQuotaCollection,
		options.Collection().SetWriteConcern(writeconcern.Majority()))}
}

// TTL cleanup can lag. Evaluate both deadlines on the database clock on every write.
func pruneChecks(window time.Duration) bson.D {
	return bson.D{{Key: "$set", Value: bson.M{
		"fat": bson.M{"$filter": bson.M{
			"input": bson.M{"$ifNull": bson.A{"$fat", bson.A{}}},
			"cond":  bson.M{"$gt": bson.A{"$$this", bson.M{"$subtract": bson.A{"$$NOW", window.Milliseconds()}}}},
		}},
		"pd": bson.M{"$filter": bson.M{
			"input": bson.M{"$ifNull": bson.A{"$pd", bson.A{}}},
			"cond":  bson.M{"$gt": bson.A{"$$this.exp", "$$NOW"}},
		}},
	}}}
}

func expireChecks(window time.Duration) bson.D {
	lastFailureDeadline := bson.M{"$add": bson.A{bson.M{"$max": "$fat"}, window.Milliseconds()}}
	return bson.D{{Key: "$set", Value: bson.M{"exp": bson.M{"$max": bson.A{
		"$$NOW", lastFailureDeadline, bson.M{"$max": "$pd.exp"},
	}}}}}
}

// TryReserve adds the caller's ObjectID only when the combined window has room.
func (r *SMSVerificationQuotaRepository) TryReserve(ctx context.Context, key string, id bson.ObjectID, p domain.SMSVerificationPolicy) (domain.SMSVerificationDecision, error) {
	used := bson.M{"$add": bson.A{bson.M{"$size": "$fat"}, bson.M{"$size": "$pd"}}}
	available := bson.M{"$and": bson.A{
		bson.M{"$lt": bson.A{used, p.MaxFailedAttempts}},
		bson.M{"$not": bson.A{bson.M{"$in": bson.A{id, "$pd.rid"}}}},
	}}
	entry := bson.M{"rid": id, "exp": bson.M{"$add": bson.A{"$$NOW", p.ReservationTimeout.Milliseconds()}}}
	claim := bson.M{"$cond": bson.A{available, bson.M{"$concatArrays": bson.A{"$pd", bson.A{entry}}}, "$pd"}}
	updates := mongo.Pipeline{
		pruneChecks(p.Window),
		{{Key: "$set", Value: bson.M{"pd": claim}}},
		expireChecks(p.Window),
	}
	opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After).
		SetProjection(bson.M{"fat": 1, "pd": 1, "now": "$$NOW"})
	var doc struct {
		Quota verificationQuotaDocument `json:"quota" bson:",inline"`
		Now   time.Time                 `json:"now" bson:"now"`
	}
	// Concurrent first upserts can race on _id. Reuse the original reservation ID.
	for attempt := 0; ; attempt++ {
		err := r.quotas.FindOneAndUpdate(ctx, bson.M{"_id": key}, updates, opts).Decode(&doc)
		if err == nil {
			break
		}
		if attempt >= 2 || !mongo.IsDuplicateKeyError(err) {
			return domain.SMSVerificationDecision{}, err
		}
	}
	var next time.Time
	for _, pending := range doc.Quota.Pending {
		if pending.ID == id {
			return domain.SMSVerificationDecision{Allowed: true, Reservation: domain.SMSVerificationReservation{
				PhoneHash: key, ReservationID: id, ExpiresAt: pending.ExpiresAt,
			}}, nil
		}
		if next.IsZero() || pending.ExpiresAt.Before(next) {
			next = pending.ExpiresAt
		}
	}
	for _, failure := range doc.Quota.FailedAt {
		if at := failure.Add(p.Window); next.IsZero() || at.Before(next) {
			next = at
		}
	}
	if next.IsZero() || doc.Now.IsZero() {
		return domain.SMSVerificationDecision{}, errors.New("invalid verification window")
	}
	return domain.SMSVerificationDecision{RetryAfter: max(time.Second, next.Sub(doc.Now))}, nil
}

// Finalize consumes only a still-live reservation. A late or duplicate result cannot mutate the window.
func (r *SMSVerificationQuotaRepository) Finalize(ctx context.Context, res domain.SMSVerificationReservation, outcome domain.SMSVerificationOutcome, p domain.SMSVerificationPolicy) (bool, error) {
	match := bson.M{"_id": res.PhoneHash, "pd": bson.M{"$elemMatch": bson.M{"rid": res.ReservationID, "exp": res.ExpiresAt}},
		"$expr": bson.M{"$gt": bson.A{res.ExpiresAt, "$$NOW"}}}
	set := bson.M{"pd": bson.M{"$filter": bson.M{
		"input": "$pd", "cond": bson.M{"$ne": bson.A{"$$this.rid", res.ReservationID}},
	}}}
	switch outcome {
	case domain.SMSVerificationSuccess:
		set["fat"] = bson.A{}
	case domain.SMSVerificationFailure:
		set["fat"] = bson.M{"$concatArrays": bson.A{"$fat", bson.A{"$$NOW"}}}
	case domain.SMSVerificationUnavailable:
		// Only release this reservation.
	default:
		return false, errors.New("invalid verification outcome")
	}
	result, err := r.quotas.UpdateOne(ctx, match, mongo.Pipeline{
		pruneChecks(p.Window),
		{{Key: "$set", Value: set}},
		expireChecks(p.Window),
	})
	if err != nil {
		return false, err
	}
	return result.MatchedCount == 1, nil
}
