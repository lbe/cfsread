package cfsread_test

import (
	"testing"
	"time"

	"github.com/lbe/cfsread"
)

func TestNopMetrics_NoPanic(_ *testing.T) {
	m := cfsread.NopMetrics{}
	m.IncCacheHit()
	m.IncCacheMiss()
	m.IncCacheBypass()
	m.IncEviction(cfsread.EvictionSize)
	m.IncEviction(cfsread.EvictionCount)
	m.IncEviction(cfsread.EvictionIdle)
	m.IncEviction(cfsread.EvictionManual)
	m.ObserveDecompress("test", 100, 200, time.Millisecond)
	m.ObserveRead(time.Millisecond)
}

func TestNopLogger_NoPanic(_ *testing.T) {
	l := cfsread.NopLogger{}
	l.Debugf("msg %s", "arg")
	l.Infof("msg %d", 42)
}

func TestMetricsInterface_TypeAssertion(_ *testing.T) {
	var _ cfsread.Metrics = cfsread.NopMetrics{}
}

func TestLoggerInterface_TypeAssertion(_ *testing.T) {
	var _ cfsread.Logger = cfsread.NopLogger{}
}
