package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/nsigel/rakuten"
)

func (a *app) newLoginCmd() *cobra.Command {
	var (
		passwordStdin bool
		resumeURL     string
	)
	cmd := &cobra.Command{
		Use:   "login [email]",
		Short: "Sign in to Rakuten",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()

			if strings.TrimSpace(resumeURL) != "" {
				acct, err := a.client.CompleteStepUp(ctx, resumeURL)
				if err != nil {
					return err
				}
				return a.printAccount(acct)
			}

			var email string
			if len(args) == 1 {
				email = strings.TrimSpace(args[0])
			} else {
				email = strings.TrimSpace(os.Getenv("RAKUTEN_EMAIL"))
			}
			if email == "" {
				return fmt.Errorf("email is required")
			}

			password, err := a.readPassword(passwordStdin)
			if err != nil {
				return err
			}

			acct, err := a.client.Login(ctx, email, password)
			if err != nil {
				return err
			}
			return a.printAccount(acct)
		},
	}
	cmd.Flags().BoolVar(&passwordStdin, "password-stdin", false, "read password from stdin")
	cmd.Flags().StringVar(&resumeURL, "resume", "", "complete sign-in verification with callback URL")
	return cmd
}

func (a *app) readPassword(fromStdin bool) (string, error) {
	if fromStdin {
		line, err := bufio.NewReader(a.in).ReadString('\n')
		if err != nil && err != io.EOF {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	if env := os.Getenv("RAKUTEN_PASSWORD"); env != "" {
		return env, nil
	}
	if f, ok := a.in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(a.errOut, "Password: ")
		raw, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(a.errOut)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	}
	return "", fmt.Errorf("password required (use --password-stdin, RAKUTEN_PASSWORD, or an interactive terminal)")
}

func (a *app) printAccount(acct *rakuten.Account) error {
	if a.output == "text" {
		fmt.Fprintf(a.out, "%s (%s)\n", acct.Name, acct.Email)
		if acct.Points != nil {
			fmt.Fprintf(a.out, "Points: %d (regular %d, limited %d)\n", acct.Points.Total, acct.Points.Regular, acct.Points.Limited)
		}
		return nil
	}
	return a.writeJSON(acct)
}

func (a *app) newLogoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Sign out",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			if err := a.client.Logout(ctx); err != nil {
				return err
			}
			_ = os.RemoveAll(filepath.Join(a.configDir, "checkouts"))
			if a.output == "text" {
				fmt.Fprintln(a.out, "Signed out")
				return nil
			}
			return a.writeJSON(map[string]any{"signedOut": true})
		},
	}
}

func (a *app) newWhoAmICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show signed-in account and points",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			acct, err := a.client.WhoAmI(ctx)
			if err != nil {
				return err
			}
			return a.printAccount(acct)
		},
	}
}

func (a *app) newSearchCmd() *cobra.Command {
	var (
		p       rakuten.SearchParams
		sortStr string
	)
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search products",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				p.Query = args[0]
			}
			if sortStr != "" {
				p.Sort = rakuten.SearchSort(strings.ToLower(strings.TrimSpace(sortStr)))
			}
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			res, err := a.client.Search(ctx, p)
			if err != nil {
				return err
			}
			if a.output == "text" {
				for _, it := range res.Items {
					fmt.Fprintf(a.out, "%s  JPY %d  %s\n", it.Ref().String(), it.PriceYen, it.Title)
				}
				fmt.Fprintf(a.out, "%d of %d results (page %d)\n", len(res.Items), res.Total, res.Page)
				return nil
			}
			return a.writeJSON(res)
		},
	}

	f := cmd.Flags()
	f.StringVar(&sortStr, "sort", "", "sort order (relevance|price_asc|price_desc|price_shipping|rating|reviews|newest)")
	f.IntVar(&p.Page, "page", 1, "page number")
	f.IntVar(&p.PageSize, "page-size", 30, "results per page")
	f.Int64Var(&p.MinPriceYen, "min-price", 0, "minimum price in JPY")
	f.Int64Var(&p.MaxPriceYen, "max-price", 0, "maximum price in JPY")
	f.Float64Var(&p.MinRating, "min-rating", 0, "minimum rating (0-5)")
	f.StringVar(&p.Category, "category", "", "category ID")
	f.Int64Var(&p.ShopID, "shop", 0, "shop ID")
	f.StringVar(&p.ShopCode, "shop-code", "", "shop code")
	f.BoolVar(&p.FreeShipping, "free-shipping", false, "free shipping only")
	f.BoolVar(&p.SuperDeal, "super-deal", false, "Super DEAL only")
	f.BoolVar(&p.IncludeSoldOut, "include-sold-out", false, "include sold-out items")
	f.StringVar(&p.Condition, "condition", "", "condition (new|used)")
	f.StringVar(&p.Region, "region", "", "delivery region")
	f.StringVar(&p.ExcludedKeyword, "exclude", "", "excluded keyword")
	return cmd
}

func (a *app) newItemCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "item <id>",
		Short: "Show item details and variants",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := rakuten.ParseItemRef(args[0])
			if err != nil {
				return err
			}
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			item, err := a.client.Item(ctx, ref)
			if err != nil {
				return err
			}
			var selected *rakuten.Variant
			if ref.VariantID != "" {
				selected, err = item.SelectVariant(ref.VariantID)
				if err != nil {
					return err
				}
			}
			if a.output == "text" {
				price := item.MinPriceYen
				if selected != nil && selected.PriceYen > 0 {
					price = selected.PriceYen
				}
				fmt.Fprintf(a.out, "%s\n%s  JPY %d  %d points  %d variants\n",
					item.Title, ref.String(), price, item.Points, len(item.Variants))
				return nil
			}
			if selected != nil {
				return a.writeJSON(struct {
					*rakuten.Item
					SelectedVariant *rakuten.Variant `json:"selectedVariant"`
				}{Item: item, SelectedVariant: selected})
			}
			return a.writeJSON(item)
		},
	}
}

func (a *app) newOffersCmd() *cobra.Command {
	var p rakuten.OfferParams
	cmd := &cobra.Command{
		Use:   "offers <id>",
		Short: "List competing shop offers",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := rakuten.ParseItemRef(args[0])
			if err != nil {
				return err
			}
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			res, err := a.client.Offers(ctx, ref, p)
			if err != nil {
				return err
			}
			if a.output == "text" {
				for _, o := range res.Offers {
					fmt.Fprintf(a.out, "%s  JPY %d  %s\n", o.Ref.String(), o.PriceYen, o.Shop.Name)
				}
				return nil
			}
			return a.writeJSON(res)
		},
	}
	cmd.Flags().StringVar(&p.Condition, "condition", "", "condition (new|used)")
	cmd.Flags().IntVar(&p.Page, "page", 1, "page number")
	cmd.Flags().IntVar(&p.PageSize, "page-size", 30, "results per page")
	return cmd
}

func (a *app) newReviewsCmd() *cobra.Command {
	var (
		p       rakuten.ReviewParams
		sortStr string
	)
	cmd := &cobra.Command{
		Use:   "reviews <id>",
		Short: "Show customer reviews",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := rakuten.ParseItemRef(args[0])
			if err != nil {
				return err
			}
			if sortStr != "" {
				p.Sort = rakuten.ReviewSort(strings.ToLower(strings.TrimSpace(sortStr)))
			}
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			res, err := a.client.Reviews(ctx, ref, p)
			if err != nil {
				return err
			}
			if a.output == "text" {
				fmt.Fprintf(a.out, "%.2f average (%d reviews)\n", res.Summary.Average, res.Summary.Total)
				for _, r := range res.Reviews {
					fmt.Fprintf(a.out, "[%d★] %s\n", r.Rating, r.Body)
				}
				return nil
			}
			return a.writeJSON(res)
		},
	}
	f := cmd.Flags()
	f.StringVar(&sortStr, "sort", "", "sort order (recent|helpful|rating)")
	f.IntVar(&p.Rating, "rating", 0, "star rating (1-5)")
	f.BoolVar(&p.ImagesOnly, "images-only", false, "only reviews with images")
	f.IntVar(&p.Page, "page", 1, "page number")
	f.IntVar(&p.PageSize, "page-size", 20, "reviews per page")
	return cmd
}

func (a *app) newCartCmd() *cobra.Command {
	cartCmd := &cobra.Command{
		Use:   "cart",
		Short: "Manage cart",
	}

	viewCmd := &cobra.Command{
		Use:   "view",
		Short: "View cart",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			cart, err := a.client.Cart(ctx)
			if err != nil {
				return err
			}
			return a.printCart(cart)
		},
	}

	var qty int
	addCmd := &cobra.Command{
		Use:   "add <id>",
		Short: "Add an item to the cart",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := rakuten.ParseItemRef(args[0])
			if err != nil {
				return err
			}
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			cart, err := a.client.AddToCart(ctx, ref, qty)
			if err != nil {
				return err
			}
			return a.printCart(cart)
		},
	}
	addCmd.Flags().IntVar(&qty, "qty", 1, "quantity")

	removeCmd := &cobra.Command{
		Use:   "remove <id>",
		Short: "Remove an item from the cart",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			var (
				cart *rakuten.Cart
				err  error
			)
			if ref, parseErr := rakuten.ParseItemRef(args[0]); parseErr == nil {
				cart, err = a.client.RemoveFromCart(ctx, ref)
			} else {
				cart, err = a.client.RemoveLine(ctx, args[0])
			}
			if err != nil {
				return err
			}
			return a.printCart(cart)
		},
	}

	clearCmd := &cobra.Command{
		Use:   "clear",
		Short: "Empty the cart",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()
			cart, err := a.client.ClearCart(ctx)
			if err != nil {
				return err
			}
			return a.printCart(cart)
		},
	}

	cartCmd.AddCommand(viewCmd, addCmd, removeCmd, clearCmd)
	return cartCmd
}

func (a *app) printCart(cart *rakuten.Cart) error {
	if a.output == "text" {
		for _, sh := range cart.Shops {
			fmt.Fprintf(a.out, "%s — JPY %d\n", sh.ShopName, sh.SubtotalYen)
			for _, it := range sh.Items {
				fmt.Fprintf(a.out, "  %s  x%d  JPY %d  %s\n", it.Ref().String(), it.Quantity, it.PriceYen, it.Title)
			}
		}
		fmt.Fprintf(a.out, "Subtotal: JPY %d (%d items)\n", cart.SubtotalYen, cart.TotalQuantity)
		return nil
	}
	return a.writeJSON(cart)
}

func (a *app) newCheckoutCmd() *cobra.Command {
	var (
		shopIDs  []int64
		address  string
		payment  string
		shipping string
		coupon   string
	)
	cmd := &cobra.Command{
		Use:   "checkout",
		Short: "Preview an order",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()

			co, err := a.client.NewCheckout(ctx, shopIDs...)
			if err != nil {
				return err
			}
			if address != "" {
				if err := co.SetAddress(ctx, address); err != nil {
					return err
				}
			}
			if payment != "" {
				if err := co.SetPayment(ctx, payment); err != nil {
					return err
				}
			}
			if shipping != "" {
				if err := co.SetShipping(ctx, shipping); err != nil {
					return err
				}
			}
			if coupon != "" {
				if err := co.ApplyCoupon(ctx, coupon); err != nil {
					return err
				}
			}

			blob, err := co.MarshalBinary()
			if err != nil {
				return err
			}
			prev := co.Preview()
			if err := writePrivateFile(a.checkoutPath(prev.CheckoutID), blob); err != nil {
				return err
			}

			if a.output == "text" {
				fmt.Fprintf(a.out, "Checkout %s — JPY %d\n", prev.CheckoutID, prev.TotalYen)
				return nil
			}
			return a.writeJSON(prev)
		},
	}

	f := cmd.Flags()
	f.Int64SliceVar(&shopIDs, "shop", nil, "shop IDs to include")
	f.StringVar(&address, "address", "", "address ID")
	f.StringVar(&payment, "payment", "", "payment option ID")
	f.StringVar(&shipping, "shipping", "", "shipping option ID")
	f.StringVar(&coupon, "coupon", "", "coupon code")
	return cmd
}

func (a *app) newOrderCmd() *cobra.Command {
	orderCmd := &cobra.Command{
		Use:   "order",
		Short: "Place orders",
	}
	placeCmd := &cobra.Command{
		Use:   "place <checkout-id>",
		Short: "Place a previewed order",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			raw, err := os.ReadFile(a.checkoutPath(id))
			if err != nil {
				return fmt.Errorf("checkout %s not found", id)
			}

			co, err := a.client.ResumeCheckout(raw)
			if err != nil {
				return err
			}
			ctx, cancel := a.timeoutCtx(cmd)
			defer cancel()

			order, err := co.Place(ctx)
			if err != nil {
				return err
			}

			switch order.Status {
			case rakuten.OrderPendingVerification:
				if updated, mErr := co.MarshalBinary(); mErr == nil {
					_ = writePrivateFile(a.checkoutPath(id), updated)
				}
			case rakuten.OrderPlaced:
				_ = os.Remove(a.checkoutPath(id))
			}

			if a.output == "text" {
				if order.Status == rakuten.OrderPendingVerification {
					fmt.Fprintf(a.out, "Card verification required: %s\n", order.VerificationURL)
					return nil
				}
				fmt.Fprintf(a.out, "Order placed: %s\n", strings.Join(order.OrderNumbers, ", "))
				return nil
			}
			return a.writeJSON(order)
		},
	}
	orderCmd.AddCommand(placeCmd)
	return orderCmd
}
