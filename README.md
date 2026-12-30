# loops-go

[![Go Reference](https://pkg.go.dev/badge/github.com/loops-so/loops-go.svg)](https://pkg.go.dev/github.com/loops-so/loops-go) [![test](https://github.com/loops-so/loops-go/actions/workflows/test.yml/badge.svg)](https://github.com/loops-so/loops-go/actions/workflows/test.yml) [![vuln](https://github.com/loops-so/loops-go/actions/workflows/vuln.yml/badge.svg)](https://github.com/loops-so/loops-go/actions/workflows/vuln.yml)

Go SDK for the [Loops](https://loops.so) API.

## Install

```sh
go get github.com/loops-so/loops-go
```

## Quickstart

```go
package main

import (
    "context"
    "log"

    loops "github.com/loops-so/loops-go"
)

func main() {
    ctx := context.Background()
    client := loops.NewClient("YOUR_API_KEY")

    err := client.SendEvent(ctx, loops.SendEventRequest{
        Email:     "user@example.com",
        EventName: "signup",
        EventProperties: map[string]any{
            "plan": "pro",
        },
        ContactProperties: map[string]any{
            "planName": "Pro",
        },
    })
    if err != nil {
        log.Fatal(err)
    }
}
```

## Client options

```go
client := loops.NewClient("YOUR_API_KEY",
    loops.WithBaseURL("https://app.loops.so/api/v1"),
    loops.WithHTTPClient(myHTTPClient),
    loops.WithUserAgent("my-app/1.0"),
    loops.WithLogger(os.Stderr), // verbose request/response logging
)
```

## Supported endpoints

- API key — `GetAPIKey`
- Contacts — `CreateContact`, `UpdateContact`, `DeleteContact`, `FindContacts`, `CheckContactSuppression`, `RemoveContactSuppression`
- Contact properties — `ListContactProperties`, `CreateContactProperty`
- Mailing lists — `ListMailingLists`
- Audience segments — `GetAudienceSegment`, `ListAudienceSegments`, `CreateAudienceSegment`
- Events — `SendEvent`
- Event patterns — `ListEventPatterns`, `GetEventPatternByName`, `GetEventPattern`
- Transactional — `SendTransactional`, `ListTransactionals`, `CreateTransactional`, `GetTransactional`, `UpdateTransactional`, `EnsureTransactionalDraft`, `PublishTransactional`, `GetTransactionalMetrics`
- Transactional groups — `CreateTransactionalGroup`, `GetTransactionalGroup`, `UpdateTransactionalGroup`, `ListTransactionalGroups`
- Email messages — `GetEmailMessage`, `UpdateEmailMessage`, `PreviewEmailMessage`, `RenderEmailMessage`, `GetEmailMessageGuardian`
- Campaigns — `CreateCampaign`, `UpdateCampaign`, `GetCampaign`, `ListCampaigns`, `GetCampaignMetrics`
- Campaign groups — `CreateCampaignGroup`, `GetCampaignGroup`, `UpdateCampaignGroup`, `ListCampaignGroups`
- Components — `GetComponent`, `ListComponents`, `CreateComponent`, `UpdateComponent`
- Themes — `GetTheme`, `ListThemes`, `CreateTheme`, `UpdateTheme`
- Footers — `ListFooters`, `CreateFooter`, `GetFooter`, `UpdateFooter`, `DeleteFooter`, `SetDefaultFooter`, `GetFooterVariant`, `UpdateFooterVariant`, `PublishFooterVariant`
- Uploads — `Upload`, `CreateUpload`, `CompleteUpload`
- Workflow groups — `CreateWorkflowGroup`, `GetWorkflowGroup`, `UpdateWorkflowGroup`, `ListWorkflowGroups`
- Workflows — `ListWorkflows`, `GetWorkflow`, `GetWorkflowNode`, `CreateWorkflow`, `UpdateWorkflow`, `DeleteWorkflow`, `ChangeWorkflowMailingList`, `CreateWorkflowNode`, `UpdateWorkflowNode`, `AddWorkflowBranch`, `RerouteNodeConnection`, `DeleteWorkflowNode`, `DeleteWorkflowNodeRecursive`, `GetWorkflowNodeMetrics`

Full reference: [pkg.go.dev/github.com/loops-so/loops-go](https://pkg.go.dev/github.com/loops-so/loops-go).

## Errors

API errors are returned as `*loops.APIError` with `StatusCode` and `Message`:

```go
if err := client.SendEvent(ctx, req); err != nil {
    var apiErr *loops.APIError
    if errors.As(err, &apiErr) {
        log.Printf("loops api error %d: %s", apiErr.StatusCode, apiErr.Message)
    }
    return err
}
```

## Retries

Requests are automatically retried with exponential backoff and jitter on timeouts, `429` and `5xx` responses (up to 2 retries).

## Cancellation and deadlines

Every method that calls the API takes a `context.Context` as its first argument. Cancel the context or set a deadline to stop the call, including the wait between retries:

```go
ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
defer cancel()

err := client.SendEvent(ctx, req)
```

The HTTP client timeout (5 seconds by default, see `WithHTTPClient`) applies to each attempt independently of the context.

## Idempotency

`SendEvent` and `SendTransactional` send an `Idempotency-Key` header with every request, and the API rejects a key it has seen in the last 24 hours. If you leave `IdempotencyKey` blank, the client generates a key for each call and reuses it for that call's automatic retries. Set your own key to also cover calls you repeat yourself. `Client.Do` does not add a key.

If no attempt succeeds but one may have reached the API (it got a `5xx`, timed out, was canceled or lost its connection), the error wraps `loops.ErrSendUnconfirmed`. The send may or may not have gone through, so check before sending it again. The last error is wrapped too, so `errors.As` and `errors.Is` still work.

```go
if errors.Is(err, loops.ErrSendUnconfirmed) {
    log.Printf("send not confirmed: %v", err)
}
```

## Pagination

Paginated list methods return a single page of results and a `*Pagination` value. Most of them take a `PaginationParams` to control page size and cursor. `ListCampaigns`, `ListTransactionals`, and `ListWorkflows` take their own params type. Each type embeds `PaginationParams` and adds a group filter (`CampaignGroupID`, `TransactionalGroupID`, or `WorkflowGroupID`):

```go
items, page, err := client.ListTransactionals(ctx, loops.ListTransactionalsParams{
    PaginationParams:     loops.PaginationParams{PerPage: 50},
    TransactionalGroupID: "grp_123",
})
if err != nil {
    log.Fatal(err)
}
// page.NextCursor is "" when there are no more pages.
```

To fetch every page, use the generic `Paginate` helper:

```go
all, err := loops.Paginate(func(cursor string) ([]loops.Transactional, *loops.Pagination, error) {
    return client.ListTransactionals(ctx, loops.ListTransactionalsParams{
        PaginationParams: loops.PaginationParams{Cursor: cursor},
    })
})
```

To process items as each page arrives, use `PaginateSeq`. It returns an iterator and fetches the next page only when the loop needs it, so a `break` stops the remaining requests:

```go
seq := loops.PaginateSeq(func(cursor string) ([]loops.Transactional, *loops.Pagination, error) {
    return client.ListTransactionals(ctx, loops.ListTransactionalsParams{
        PaginationParams: loops.PaginationParams{Cursor: cursor},
    })
})
for item, err := range seq {
    if err != nil {
        return err
    }
    fmt.Println(item.ID)
}
```

## Deleting workflows

`DeleteWorkflow` takes two attempts when the workflow is sending or has queued contacts. The first attempt fails with an error wrapping `loops.ErrWorkflowDeleteConfirmationRequired`, whose message describes the impact. Retry with the same `ExpectedRevisionID` and `ConfirmDelete` set to `true` to delete the workflow, stop sending it, and cancel its queued contacts.

```go
rev := workflow.WorkflowRevisionID

err := client.DeleteWorkflow(ctx, workflow.ID, loops.DeleteWorkflowRequest{ExpectedRevisionID: rev})
if errors.Is(err, loops.ErrWorkflowDeleteConfirmationRequired) {
    err = client.DeleteWorkflow(ctx, workflow.ID, loops.DeleteWorkflowRequest{
        ExpectedRevisionID: rev,
        ConfirmDelete:      true,
    })
}
if err != nil {
    log.Fatal(err)
}
```

A stale `ExpectedRevisionID` also fails, as a plain `*loops.APIError` with `StatusCode` 409. Refetch the workflow for a current revision token and retry. The confirmation error wraps an `*APIError` too, so `errors.As` still reaches the status code and message.

## Uploads

`Upload` is a one-call helper that requests a presigned URL, uploads the bytes, and finalizes the asset. Supported content types are `image/jpeg`, `image/png`, `image/gif` and `image/webp`, up to 4 MB.

```go
f, err := os.Open("hero.png")
if err != nil {
    log.Fatal(err)
}
defer f.Close()
stat, err := f.Stat()
if err != nil {
    log.Fatal(err)
}

asset, err := client.Upload(ctx, loops.UploadRequest{
    EmailMessageID: "em_abc123",
    ContentType:    "image/png",
    ContentLength:  stat.Size(),
    Body:           f,
})
if err != nil {
    log.Fatal(err)
}
// asset.FinalURL is the public URL to reference in your email LMX.
```

For finer control, call `CreateUpload` and `CompleteUpload` directly and do the `PUT` to the presigned URL yourself.

## Escape hatch

`Client.Do` is a low-level entry point for endpoints that do not yet have a dedicated method. It shares the client's auth, User-Agent, retries and backoff. The body is JSON-encoded when non-nil; pass `json.RawMessage` to forward a pre-encoded payload. The raw `*http.Response` is returned so the caller decides how to handle non-2xx — close the body when done.

```go
resp, err := client.Do(ctx, http.MethodPost, "/contacts/create", map[string]any{
    "email": "user@example.com",
})
if err != nil {
    return err
}
defer resp.Body.Close()
```

## Webhooks

Loops delivers signed events to your configured endpoint. `VerifyWebhook` checks the `webhook-id`, `webhook-timestamp`, and `webhook-signature` headers against your dashboard signing secret (the `whsec_…` value) and rejects a delivery whose timestamp is more than 5 minutes from the current time, and `ParseWebhook` decodes the raw body into a typed event.

Read the raw request body **before** any JSON decoding — the signature is computed over the exact bytes.

```go
func handler(w http.ResponseWriter, r *http.Request) {
    body, err := io.ReadAll(r.Body)
    if err != nil {
        http.Error(w, "bad request", http.StatusBadRequest)
        return
    }

    if err := loops.VerifyWebhook(os.Getenv("LOOPS_SIGNING_SECRET"), r.Header, body); err != nil {
        http.Error(w, "invalid signature", http.StatusUnauthorized)
        return
    }

    event, err := loops.ParseWebhook(body)
    if err != nil {
        http.Error(w, "bad payload", http.StatusBadRequest)
        return
    }

    switch e := event.(type) {
    case *loops.WebhookContactCreatedPayload:
        log.Printf("contact created: %s", e.Contact.Email)
    case *loops.WebhookEmailDeliveredPayload:
        log.Printf("delivered to %s (%s)", e.ContactIdentity.Email, e.SourceType)
    default:
        log.Printf("unhandled event: %s", event.Type())
    }

    w.WriteHeader(http.StatusOK)
}
```

The timestamp check prevents the replay of a captured delivery. Pass `loops.WithWebhookTimestampTolerance(d)` to `VerifyWebhook` to change the window.

## License

MIT
