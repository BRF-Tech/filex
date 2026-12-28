package handlers_test

// A caller confined to a folder has only the assistant conversations used
// inside it (GHSA-42v3-jxq4-xg9j).
//
// RED PROOF (before): every route loaded a conversation by the person's id
// alone, so a key confined to one folder listed, read, continued, undid and
// deleted the conversations its owner had about the rest of their files.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/assistant"
	"github.com/brf-tech/filex/backend/internal/model"
)

const convsPath = "/api/files/assistant/conversations"

type rootedConvs struct {
	*e2eAIFixture
	llm *llmFake
}

func newRootedConvs(t *testing.T, turns ...llmTurn) *rootedConvs {
	f := newE2eAIFixture(t)
	llm := newLLMFake(t, turns...)
	assistantOn(t, f.store, llm, func(s *assistant.Settings) { s.RequestsPerMinute = 500 })
	return &rootedConvs{e2eAIFixture: f, llm: llm}
}

func (c *rootedConvs) key(t *testing.T, root string) string {
	t.Helper()
	scopes := "read,write,delete"
	if root != "" {
		scopes += ",root:" + root
	}
	return personKey(t, c.store, c.memberID, scopes)
}

// say sends a message and answers the conversation's id.
func (c *rootedConvs) say(t *testing.T, key, text string, in int64) int64 {
	t.Helper()
	body := map[string]any{"message": text}
	if in > 0 {
		body["conversation_id"] = in
	}
	code, evs, raw := c.chat(t, key, body)
	require.Equal(t, http.StatusOK, code, raw)
	return int64(lastDone(t, evs)["id"].(float64))
}

func (c *rootedConvs) titles(t *testing.T, key string) []string {
	t.Helper()
	code, raw := c.call(t, nil, key, http.MethodGet, convsPath, "")
	require.Equal(t, http.StatusOK, code, raw)
	var body struct {
		Conversations []struct {
			Title string `json:"title"`
		} `json:"conversations"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &body))
	out := []string{}
	for _, r := range body.Conversations {
		out = append(out, r.Title)
	}
	return out
}

// refusedEverywhere: each route answers id as it answers an id that is
// nothing.
func (c *rootedConvs) refusedEverywhere(t *testing.T, key string, id int64, what string) {
	t.Helper()
	for _, d := range []struct{ method, path, body string }{
		{http.MethodGet, convsPath + "/%d", ""},
		{http.MethodPost, convsPath + "/%d/decide", `{"approve":true}`},
		{http.MethodPost, convsPath + "/%d/undo", `{"step_id":1}`},
		{http.MethodPost, "/api/files/assistant/chat", `{"message":"go on","conversation_id":%d}`},
		{http.MethodDelete, convsPath + "/%d", ""},
	} {
		at := func(id int64) (int, string) {
			if d.path == "/api/files/assistant/chat" {
				return c.call(t, nil, key, d.method, d.path, fmt.Sprintf(d.body, id))
			}
			return c.call(t, nil, key, d.method, fmt.Sprintf(d.path, id), d.body)
		}
		missCode, missRaw := at(987654)
		code, raw := at(id)
		assert.Equal(t, http.StatusNotFound, code, "%s: %s %s: %s", what, d.method, d.path, raw)
		assert.Equal(t, missCode, code, "%s: %s %s", what, d.method, d.path)
		assert.Equal(t, missRaw, raw, "%s: %s %s", what, d.method, d.path)
	}
}

func TestAssistantRoot_AConfinedKeyHasOnlyItsFoldersConversations(t *testing.T) {
	c := newRootedConvs(t)
	owner, docs, kasa := c.key(t, ""), c.key(t, "depo://docs"), c.key(t, "depo://kasa")
	below, wide := c.key(t, "depo://docs/alt"), c.key(t, "depo://")

	ofOwner := c.say(t, owner, "about everything", 0)
	ofKasa := c.say(t, kasa, "about kasa", 0)
	ofDocs := c.say(t, docs, "about docs", 0)
	ofBelow := c.say(t, below, "about docs/alt", 0)
	// One kept before roots were: its document names none.
	old, err := c.store.CreateAssistantConversation(context.Background(), &model.AssistantConversation{
		UserID: c.memberID, Key: "old", Title: "an old one", State: `{"v":1,"system":"s"}`, CreatedMs: 1, UpdatedMs: 1,
	})
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{"about everything", "about kasa", "about docs", "about docs/alt", "an old one"}, c.titles(t, owner))
	assert.ElementsMatch(t, []string{"about docs", "about docs/alt"}, c.titles(t, docs))
	assert.Equal(t, []string{"about docs/alt"}, c.titles(t, below))
	assert.ElementsMatch(t, []string{"about kasa", "about docs", "about docs/alt"}, c.titles(t, wide))

	asked := len(c.llm.requests())
	c.refusedEverywhere(t, docs, ofOwner, "the owner's")
	c.refusedEverywhere(t, docs, ofKasa, "another folder's")
	c.refusedEverywhere(t, docs, old.ID, "one that names no root")
	c.refusedEverywhere(t, below, ofDocs, "the folder above")
	assert.Len(t, c.llm.requests(), asked, "nothing of them reached the model")

	c.say(t, docs, "and more", ofBelow)
	code, raw := c.call(t, nil, docs, http.MethodGet, fmt.Sprintf(convsPath+"/%d", ofDocs), "")
	assert.Equal(t, http.StatusOK, code, raw)

	// All of them, for the confined key: its own alone.
	code, raw = c.call(t, nil, docs, http.MethodDelete, convsPath, "")
	assert.Equal(t, http.StatusNoContent, code, raw)
	assert.ElementsMatch(t, []string{"about everything", "about kasa", "an old one"}, c.titles(t, owner))

	code, raw = c.call(t, nil, kasa, http.MethodDelete, fmt.Sprintf(convsPath+"/%d", ofKasa), "")
	assert.Equal(t, http.StatusNoContent, code, raw)
	code, _ = c.call(t, nil, owner, http.MethodDelete, convsPath, "")
	assert.Equal(t, http.StatusNoContent, code)
	assert.Empty(t, c.titles(t, owner))
}

// A conversation a wider caller goes on with holds what they read, so it is
// no longer the narrower key's.
func TestAssistantRoot_AWiderCallerTakesTheConversationWithThem(t *testing.T) {
	c := newRootedConvs(t)
	owner, docs := c.key(t, ""), c.key(t, "depo://docs")
	id := c.say(t, docs, "about docs", 0)
	c.say(t, owner, "now look at kasa", id)
	assert.Empty(t, c.titles(t, docs))
	c.refusedEverywhere(t, docs, id, "gone on with by the owner")
	assert.Equal(t, []string{"about docs"}, c.titles(t, owner))
}

// The confined key's own are found behind any number of others.
func TestAssistantRoot_TheListIsNotCutByTheOnesItLeavesOut(t *testing.T) {
	c := newRootedConvs(t)
	docs := c.key(t, "depo://docs")
	c.say(t, docs, "about docs", 0)
	for i := 0; i < 105; i++ {
		_, err := c.store.CreateAssistantConversation(context.Background(), &model.AssistantConversation{
			UserID: c.memberID, Key: fmt.Sprintf("k%d", i), Title: "newer", State: `{"v":1,"root":"*"}`,
			CreatedMs: 1 << 50, UpdatedMs: 1 << 50,
		})
		require.NoError(t, err)
	}
	assert.Equal(t, []string{"about docs"}, c.titles(t, docs))
	assert.Len(t, c.titles(t, c.key(t, "")), 100)
}
