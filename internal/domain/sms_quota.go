package domain

import "time"

// SMSQuotaPolicy defines per-phone and application-wide attempt limits.
type SMSQuotaPolicy struct {
	PhoneInterval      time.Duration
	PhoneDailyLimit    int
	GlobalDailyLimit   int
	GlobalMonthlyLimit int
}

// SMSLimitReason identifies which limit determined the wait.
type SMSLimitReason string

const (
	SMSPhoneInterval SMSLimitReason = "phone_interval"
	SMSPhoneDaily    SMSLimitReason = "phone_daily"
	SMSGlobalDaily   SMSLimitReason = "global_daily"
	SMSGlobalMonthly SMSLimitReason = "global_monthly"
)

// SMSQuotaDecision reports either a committed attempt or a denial without writes.
type SMSQuotaDecision struct {
	Allowed      bool
	Reason       SMSLimitReason
	RetryAt      time.Time
	MonthlyCount int
}

// SMSQuotaUsage represents counters in the current Beijing calendar periods.
type SMSQuotaUsage struct {
	PhoneDaily    int
	LastSent      time.Time
	GlobalDaily   int
	GlobalMonthly int
}

// Check returns the longest applicable wait. Global limits take precedence on ties.
func (p SMSQuotaPolicy) Check(now time.Time, usage SMSQuotaUsage) SMSQuotaDecision {
	y, m, d := now.Date()
	midnight := time.Date(y, m, d+1, 0, 0, 0, 0, now.Location())
	var decision SMSQuotaDecision
	block := func(reason SMSLimitReason, until time.Time) {
		if !until.Before(decision.RetryAt) {
			decision.Reason, decision.RetryAt = reason, until
		}
	}
	if next := usage.LastSent.Add(p.PhoneInterval); now.Before(next) {
		block(SMSPhoneInterval, next)
	}
	if usage.PhoneDaily >= p.PhoneDailyLimit {
		block(SMSPhoneDaily, midnight)
	}
	if usage.GlobalDaily >= p.GlobalDailyLimit {
		block(SMSGlobalDaily, midnight)
	}
	if usage.GlobalMonthly >= p.GlobalMonthlyLimit {
		block(SMSGlobalMonthly, time.Date(y, m+1, 1, 0, 0, 0, 0, now.Location()))
	}
	if decision.Reason == "" {
		decision.Allowed = true
		decision.MonthlyCount = usage.GlobalMonthly + 1
	}
	return decision
}
