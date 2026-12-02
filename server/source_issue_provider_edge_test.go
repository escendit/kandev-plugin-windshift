package main

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestProviderRejectsRequestsWithoutAContext(t *testing.T) {
	f := newProviderFixture(t)
	_, err := f.plugin.GetSourceIssueProviderCapabilities(context.Background(), &pluginsdk.SourceIssueProviderCapabilitiesRequest{SourceId: "42"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), err)
	_, err = f.plugin.ApplySourceIssueProviderWriteback(context.Background(), &pluginsdk.SourceIssueProviderWritebackRequest{
		SourceId: "42", Operation: "comment", Body: "x", OperationId: "op", ExpectedRevision: "r"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), err)
}

func TestProviderRejectsAnotherProvidersRequests(t *testing.T) {
	f := newProviderFixture(t)
	ctx := providerContext("ws-a", "task-1")
	ctx.ProviderId = "jira"
	_, err := f.plugin.GetSourceIssueProviderCapabilities(context.Background(), &pluginsdk.SourceIssueProviderCapabilitiesRequest{Context: ctx, SourceId: "42"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), err)
}

func TestProviderRejectsATaskFromAnotherWorkspace(t *testing.T) {
	f := newProviderFixture(t)
	f.configure(t, "ws-b")
	require.NoError(t, f.plugin.store().SetEnabled(context.Background(), "ws-b", true))
	_, err := f.plugin.GetSourceIssueProviderCapabilities(context.Background(), &pluginsdk.SourceIssueProviderCapabilitiesRequest{
		Context: providerContext("ws-b", "task-1"), SourceId: "42"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), err)
}

func TestProviderCommentReceiptWithoutACommentID(t *testing.T) {
	f := newProviderFixture(t, map[string]func(http.ResponseWriter){
		"POST /rest/api/v2/items/42/comments": func(w http.ResponseWriter) { w.WriteHeader(204) },
	})
	resp, err := f.writeback(t, &pluginsdk.SourceIssueProviderWritebackRequest{
		Operation: "comment", Body: "hi", OperationId: "op-1", ExpectedRevision: f.revision(t)})
	require.NoError(t, err)
	assert.Equal(t, "comment:op-1", resp.GetReceiptId())
}

func TestProviderAppliesConcurrentRetriesOnce(t *testing.T) {
	f := newProviderFixture(t)
	rev := f.revision(t)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = f.writeback(t, &pluginsdk.SourceIssueProviderWritebackRequest{
				Operation: "comment", Body: "hi", OperationId: "op-same", ExpectedRevision: rev})
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		assert.NoError(t, err)
	}
	assert.Len(t, f.postsTo("/rest/api/v2/items/42/comments"), 1)
}
