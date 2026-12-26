# rakuten

Go client and CLI for Rakuten Ichiba (`rakuten.co.jp`).

## Install

```bash
go get github.com/nsigel/rakuten
go install github.com/nsigel/rakuten/cmd/rakuten@latest
```

## Library

### Catalog

```go
client, err := rakuten.New(rakuten.Options{})
if err != nil {
	log.Fatal(err)
}

res, err := client.Search(ctx, rakuten.SearchParams{
	Query:        "抹茶",
	MinPriceYen:  1000,
	FreeShipping: true,
	Sort:         rakuten.SortPriceAsc,
})
if err != nil {
	log.Fatal(err)
}

item, err := client.Item(ctx, res.Items[0].Ref())
if err != nil {
	log.Fatal(err)
}
fmt.Println(item.Title, len(item.Variants))

reviews, err := client.Reviews(ctx, item.Ref(), rakuten.ReviewParams{
	Sort: rakuten.ReviewSortHelpful,
})
if err != nil {
	log.Fatal(err)
}
fmt.Println(reviews.Summary.Average, len(reviews.Reviews))
```

### Account, Cart & Checkout

```go
client, err := rakuten.New(rakuten.Options{
	SessionStore: rakuten.NewFileStore("session.json"),
})
if err != nil {
	log.Fatal(err)
}

if _, err := client.Login(ctx, email, password); err != nil {
	log.Fatal(err)
}

if _, err := client.AddToCart(ctx, rakuten.ItemRef{ShopID: 200001, ItemID: 100001}, 1); err != nil {
	log.Fatal(err)
}

co, err := client.NewCheckout(ctx)
if err != nil {
	log.Fatal(err)
}

if err := co.ApplyCoupon(ctx, "SAVE300"); err != nil {
	log.Fatal(err)
}

order, err := co.Place(ctx)
if err != nil {
	log.Fatal(err)
}
if order.Status == rakuten.OrderPendingVerification {
	fmt.Println("Complete card verification:", order.VerificationURL)
}
```

## CLI

```bash
# Catalog
rakuten search "matcha" --min-price 1000 --free-shipping
rakuten item 200001:100001
rakuten offers 200001:100001
rakuten reviews 200001:100001 --sort helpful

# Account & shopping
rakuten login user@example.jp
rakuten whoami
rakuten cart add 200001:100001
rakuten cart view
rakuten checkout
rakuten order place <checkout-id>
```

`rakuten login` prompts for a password on a terminal, or reads from `--password-stdin` / `RAKUTEN_PASSWORD`. `checkout` uses account defaults; pass option IDs returned by `checkout` to `--address`, `--payment`, `--shipping`, or `--coupon`. Use `-o text` for plain text output (default is JSON).

## Testing

```bash
go test -race ./...
RAKUTEN_LIVE=1 go test -v -run TestLiveSmoke .
```

## License

MIT
