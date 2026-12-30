package nfssrv

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSaves_OneVersionForOneSave(t *testing.T) {
	var s saves
	at := time.Now()
	assert.True(t, s.first("a", at))
	s.wrote("a", at)
	for i := 1; i <= 100; i++ { // a long copy: a piece every 50 seconds
		now := at.Add(time.Duration(i) * 50 * time.Second)
		assert.False(t, s.first("a", now))
		s.wrote("a", now)
	}
	assert.True(t, s.first("b", at))
	assert.True(t, s.first("a", at.Add(101*50*time.Second+time.Minute)))
}

func TestSaves_AreBounded(t *testing.T) {
	var s saves
	at := time.Now()
	for i := 0; i < 3*savesMax; i++ {
		s.wrote(strconv.Itoa(i), at)
	}
	assert.LessOrEqual(t, len(s.last), savesMax)
}
