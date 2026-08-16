package main

import (
	"log"
	"mms/app/config"
	"mms/app/database"
	"mms/app/routes/auth"
	"mms/app/services"
	"net/url"
	"strings"

	"mms/app/routes/cars"
	"mms/app/routes/clients"
	"mms/app/routes/dashboard"
	"mms/app/routes/debts"
	"mms/app/routes/expenses"
	"mms/app/routes/reports"
	"mms/app/routes/settings"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/gofiber/template/html/v2"
)

func main() {
	// Initialize Configuration and Database
	config.InitDB()
	db := config.GetDB()

	// Run Migrations
	if err := database.RunMigrations(db); err != nil {
		log.Fatalf("Migration failed: %v", err)
	}

	// Initialize Template Engine
	engine := html.New("./app/templates", ".html")
	engine.AddFunc("substr", func(s string, start, end int) string {
		if len(s) == 0 {
			return ""
		}
		if start < 0 {
			start = 0
		}
		if end > len(s) {
			end = len(s)
		}
		if start > end {
			return ""
		}
		return s[start:end]
	})
	engine.AddFunc("addInt", func(a, b int) int {
		return a + b
	})
	engine.Reload(true) // Development mode

	// Create Fiber App
	app := fiber.New(fiber.Config{
		AppName:     "MMS - Motor Management System",
		Views:       engine,
		ViewsLayout: "layouts/main",
	})

	// Add Middleware
	app.Use(logger.New())
	app.Use(recover.New())
	app.Use(securityHeaders)
	app.Use(enforceSameOrigin)

	// Register Routes
	auth.SetupAuthRoutes(app)
	dashboard.SetupDashboardRoutes(app)
	cars.SetupCarRoutes(app)
	clients.SetupClientRoutes(app)
	expenses.SetupExpenseRoutes(app)
	debts.SetupDebtRoutes(app)
	reports.SetupReportRoutes(app)
	settings.SetupSettingsRoutes(app)

	// Start debt reminder scheduler
	services.StartDebtReminderScheduler()

	app.Get("/", func(c *fiber.Ctx) error {
		return c.Redirect("/auth/login")
	})

	// Start Server
	log.Fatal(app.Listen(":8082"))
}

// contentSecurityPolicy is the policy sent with every response.
//
// It is written against what the templates actually load — the Tailwind Play CDN, Font Awesome
// from cdnjs, and Inter from Google Fonts — and nothing else, so an injected <script src> or a
// data exfiltration to a third-party host is refused by the browser. Three directives are the
// point of it: frame-ancestors 'none' stops this application being framed (clickjacking),
// form-action 'self' stops an injected form posting a session-authenticated request somewhere
// else, and connect-src 'self' keeps XHR/fetch inside this origin.
//
// script-src has to allow 'unsafe-inline': every page in this system declares its behaviour in
// inline <script> blocks and inline onclick attributes, so a nonce-based policy would require
// rewriting all sixteen templates, which is out of scope here. The policy is still worth
// sending — it removes the ability to load executable code from an arbitrary host, which is the
// step an injected payload needs.
const contentSecurityPolicy = "default-src 'self'; " +
	"base-uri 'self'; " +
	"object-src 'none'; " +
	"frame-ancestors 'none'; " +
	"form-action 'self'; " +
	"img-src 'self' data: blob:; " +
	"font-src 'self' https://fonts.gstatic.com https://cdnjs.cloudflare.com data:; " +
	"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com https://cdnjs.cloudflare.com; " +
	"script-src 'self' 'unsafe-inline' 'unsafe-eval' https://cdn.tailwindcss.com; " +
	"connect-src 'self'"

// securityHeaders attaches the response headers this application was serving none of.
//
// Every page here is behind a session and every one of them reports financial data, yet the
// responses carried no framing protection, no content-type pinning, no referrer policy, no
// content security policy and no cache directive at all — so the pages were framable, sniffable,
// leaked their URLs to third parties through the Referer header, and were stored by the browser
// where the Back button could resurface them after a sign-out.
//
// Strict-Transport-Security is sent only when the request actually arrived over TLS. Announcing
// it over plain HTTP would be ignored by browsers anyway, and asserting it from a deployment
// that is currently reachable over HTTP only would lock clients out of it.
func securityHeaders(c *fiber.Ctx) error {
	c.Set("Content-Security-Policy", contentSecurityPolicy)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("X-Frame-Options", "DENY")
	c.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	c.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=(), payment=(), usb=()")

	// Nothing this application serves is cacheable: every document is rendered per request from
	// live data and every API response is scoped to the caller's session. no-store also keeps a
	// signed-out browser from redisplaying an authenticated page from its own cache.
	c.Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
	c.Set("Pragma", "no-cache")

	if isSecureRequest(c) {
		c.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}

	return c.Next()
}

// isSecureRequest reports whether the request reached this process over TLS, directly or through
// a terminating proxy. The session cookie's Secure attribute and the HSTS header both depend on
// it, and both must be decided per request rather than assumed: this deployment answers on plain
// HTTP today, and asserting either unconditionally would make sign-in impossible.
func isSecureRequest(c *fiber.Ctx) bool {
	if c.Protocol() == "https" {
		return true
	}
	return strings.EqualFold(c.Get("X-Forwarded-Proto"), "https")
}

// enforceSameOrigin refuses a state-changing request that a browser made from another site.
//
// The cookie is SameSite=Lax, which keeps it off cross-site POSTs, but that is not the whole
// story: POST /auth/logout does not need the cookie to have an effect, because its response
// CLEARS the cookie — so any page on the internet could sign a user out of this application with
// a hidden auto-submitting form. Comparing Origin (falling back to Referer) against the host
// this request was addressed to closes that, and closes the same door for every other write
// endpoint.
//
// A request carrying neither header is allowed through: that is a non-browser client such as
// curl or a script, which is not subject to cross-site request forgery in the first place, and
// refusing it would break every programmatic caller. Browsers attach at least one of the two to
// a cross-site POST, which is the case this guard exists for.
func enforceSameOrigin(c *fiber.Ctx) error {
	switch c.Method() {
	case fiber.MethodGet, fiber.MethodHead, fiber.MethodOptions:
		return c.Next()
	}

	host := c.Hostname()
	if origin := c.Get(fiber.HeaderOrigin); origin != "" {
		if !originMatchesHost(origin, host) {
			log.Printf("[SECURITY] rejected cross-origin %s %s from origin %q", c.Method(), c.Path(), origin)
			return c.Status(403).JSON(fiber.Map{"error": "Cross-origin request refused"})
		}
		return c.Next()
	}
	if referer := c.Get(fiber.HeaderReferer); referer != "" {
		if !originMatchesHost(referer, host) {
			log.Printf("[SECURITY] rejected cross-origin %s %s with referer %q", c.Method(), c.Path(), referer)
			return c.Status(403).JSON(fiber.Map{"error": "Cross-origin request refused"})
		}
	}
	return c.Next()
}

// originMatchesHost reports whether an Origin or Referer value names the same host:port the
// request was addressed to. Comparison is on the parsed host so that a value merely beginning
// with the expected string ("http://127.0.0.1:8082.evil.test") cannot pass.
func originMatchesHost(value, host string) bool {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" {
		return false
	}
	return strings.EqualFold(parsed.Host, host)
}
