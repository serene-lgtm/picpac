package mongodb

import (
	"context"
	"errors"
	"fmt"
	"time"

	"pack_mate/internal/domain"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readconcern"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"
)

type smsPhoneQuotaDocument struct {
	PhoneHash string    `json:"phone_hash" bson:"_id"`
	Day       string    `json:"day" bson:"day"`
	Count     int       `json:"count" bson:"cnt"`
	LastSent  time.Time `json:"last_sent_at" bson:"lst"`
}

type smsGlobalQuotaDocument struct {
	ID           string `json:"id" bson:"_id"`
	Day          string `json:"day" bson:"day"`
	DailyCount   int    `json:"daily_count" bson:"dcnt"`
	Month        string `json:"month" bson:"mon"`
	MonthlyCount int    `json:"monthly_count" bson:"mcnt"`
}

// SMSQuotaRepository persists send attempts without storing phone numbers or codes.
type SMSQuotaRepository struct {
	phones, global *mongo.Collection
}

// NewSMSQuotaRepository binds the two counters to the same MongoDB client.
func NewSMSQuotaRepository(db *mongo.Database) *SMSQuotaRepository {
	return &SMSQuotaRepository{phones: db.Collection("sms_phone_quotas"), global: db.Collection("sms_global_quotas")}
}

// TryConsume returns an allowance only after both writes have committed.
func (r *SMSQuotaRepository) TryConsume(ctx context.Context, phoneHash string, now time.Time, policy domain.SMSQuotaPolicy) (domain.SMSQuotaDecision, error) {
	session, err := r.phones.Database().Client().StartSession()
	if err != nil {
		return domain.SMSQuotaDecision{}, err
	}
	defer session.EndSession(ctx)
	opts := options.Transaction().SetReadConcern(readconcern.Snapshot()).SetWriteConcern(writeconcern.Majority())
	// Concurrent first upserts can report duplicate key instead of a retryable write conflict.
	for attempt := 0; ; attempt++ {
		var decision domain.SMSQuotaDecision
		_, err = session.WithTransaction(ctx, func(tx context.Context) (any, error) {
			result, consumeErr := r.consume(tx, phoneHash, now, policy)
			decision = result
			return nil, consumeErr
		}, opts)
		if err == nil {
			return decision, nil
		}
		if attempt >= 2 || !mongo.IsDuplicateKeyError(err) {
			return domain.SMSQuotaDecision{}, err
		}
	}
}

func (r *SMSQuotaRepository) consume(ctx context.Context, hash string, now time.Time, policy domain.SMSQuotaPolicy) (domain.SMSQuotaDecision, error) {
	var phone smsPhoneQuotaDocument
	var global smsGlobalQuotaDocument
	phoneKey, globalKey := bson.M{"_id": hash}, bson.M{"_id": "sms"}
	if err := r.phones.FindOne(ctx, phoneKey).Decode(&phone); err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return domain.SMSQuotaDecision{}, err
	}
	if err := r.global.FindOne(ctx, globalKey).Decode(&global); err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return domain.SMSQuotaDecision{}, err
	}

	day, month := now.Format(time.DateOnly), now.Format("2006-01")
	if phone.Day > day || global.Day > day || global.Month > month {
		return domain.SMSQuotaDecision{}, fmt.Errorf("stale SMS quota period")
	}
	usage := domain.SMSQuotaUsage{LastSent: phone.LastSent}
	if phone.Day == day {
		usage.PhoneDaily = phone.Count
	}
	if global.Day == day {
		usage.GlobalDaily = global.DailyCount
	}
	if global.Month == month {
		usage.GlobalMonthly = global.MonthlyCount
	}
	decision := policy.Check(now, usage)
	if !decision.Allowed {
		return decision, nil
	}

	phone = smsPhoneQuotaDocument{PhoneHash: hash, Day: day, Count: usage.PhoneDaily + 1, LastSent: now.UTC()}
	global = smsGlobalQuotaDocument{ID: "sms", Day: day, DailyCount: usage.GlobalDaily + 1, Month: month, MonthlyCount: decision.MonthlyCount}
	upsert := options.Replace().SetUpsert(true)
	if _, err := r.phones.ReplaceOne(ctx, phoneKey, phone, upsert); err != nil {
		return domain.SMSQuotaDecision{}, err
	}
	if _, err := r.global.ReplaceOne(ctx, globalKey, global, upsert); err != nil {
		return domain.SMSQuotaDecision{}, err
	}
	return decision, nil
}
