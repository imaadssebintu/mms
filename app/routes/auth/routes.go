package auth

import (
	"log"
	"mms/app/config"
	"mms/app/database"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

func SetupAuthRoutes(app *fiber.App) {
	auth := app.Group("/auth")

	auth.Get("/login", ShowLoginPage)
	// Credential endpoints are rate limited per client address. Without a limit, sign-in,
	// recovery and reset accepted unlimited attempts at full speed: a password could be
	// guessed and an address list enumerated as fast as the network allowed, and there was
	// nothing to slow either down. The window is deliberately generous enough for a person
	// who mistypes a password several times and tight enough that scripted guessing stops
	// being practical.
	auth.Post("/login", credentialLimiter(10, time.Minute), LoginAPI)
	auth.Post("/logout", LogoutAPI)

	auth.Get("/forgot-password", ShowForgotPasswordPage)
	auth.Post("/forgot-password", credentialLimiter(5, 15*time.Minute), ForgotPasswordAPI)
	auth.Get("/reset-password", ShowResetPasswordPage)
	auth.Post("/reset-password", credentialLimiter(10, 15*time.Minute), ResetPasswordAPI)

	protected := auth.Group("/me")
	protected.Use(AuthMiddleware)
	protected.Get("/", GetMeAPI)
}

// attemptWindow counts the requests one client address has made inside the current window.
type attemptWindow struct {
	count   int
	resetAt time.Time
}

// attemptCounter is a fixed-window request counter keyed by client address.
//
// It is written here, on the standard library, rather than taken from Fiber's own limiter
// middleware: that middleware pulls in a message-pack dependency this module does not require,
// and adding one is out of scope. A fixed window is the right shape for credential endpoints —
// the guarantee needed is "no more than N attempts from one address per window", and the
// counter is exact within each window.
//
// Entries are swept lazily, so memory stays proportional to the number of distinct addresses
// seen inside one window rather than growing for the life of the process.
type attemptCounter struct {
	mu       sync.Mutex
	max      int
	window   time.Duration
	attempts map[string]*attemptWindow
}

func newAttemptCounter(max int, window time.Duration) *attemptCounter {
	return &attemptCounter{max: max, window: window, attempts: make(map[string]*attemptWindow)}
}

// allow records an attempt for key and reports whether it is within the limit.
func (a *attemptCounter) allow(key string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.attempts) > 1024 {
		for k, w := range a.attempts {
			if now.After(w.resetAt) {
				delete(a.attempts, k)
			}
		}
	}

	window, ok := a.attempts[key]
	if !ok || now.After(window.resetAt) {
		a.attempts[key] = &attemptWindow{count: 1, resetAt: now.Add(a.window)}
		return true
	}

	window.count++
	return window.count <= a.max
}

// credentialLimiter builds a per-address rate limiter for one credential endpoint.
//
// The key is the client address rather than the submitted identifier, because the identifier is
// exactly what an attacker varies. The rejection body carries the same shape as every other
// error on these endpoints, so the sign-in page renders it through its existing error path.
func credentialLimiter(max int, window time.Duration) fiber.Handler {
	counter := newAttemptCounter(max, window)
	return func(c *fiber.Ctx) error {
		if counter.allow(c.IP(), time.Now()) {
			return c.Next()
		}
		// Worth a log line: repeated rejections here are the signature of a guessing or
		// enumeration attempt, and nothing else in this application would show it.
		log.Printf("[AUTH] rate limit reached for %s on %s", c.IP(), c.Path())
		return c.Status(429).JSON(fiber.Map{"error": "Too many attempts. Please wait a moment and try again."})
	}
}

// unauthorized answers a request that carries no usable session, as a redirect for a page and
// as JSON for an API call. Both branches existed inline three times over; sharing them keeps
// every rejection identical.
func unauthorized(c *fiber.Ctx, message string) error {
	if strings.HasPrefix(c.Path(), "/api/") {
		return c.Status(401).JSON(fiber.Map{"error": message})
	}
	return c.Redirect("/auth/login")
}

func AuthMiddleware(c *fiber.Ctx) error {
	tokenString := c.Cookies("jwt_token")

	if tokenString == "" {
		authHeader := c.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			tokenString = strings.TrimPrefix(authHeader, "Bearer ")
		}
	}

	if tokenString == "" {
		return unauthorized(c, "Unauthorized")
	}

	claims, err := ValidateJWT(tokenString)
	if err != nil {
		return unauthorized(c, "Invalid token")
	}

	// Resolve the identity from the database on every request, and FAIL CLOSED when it cannot
	// be resolved. This lookup used to fall back to constructing a user from the token's own
	// claims whenever it returned an error — including sql.ErrNoRows — so a token naming a
	// user id and address that no row owns was accepted as that user, and every handler
	// downstream (including /auth/me/, which echoes the identity straight back) treated the
	// attacker's claims as authenticated fact. A token is a claim about who the caller is; the
	// database is the authority on whether that person exists.
	db := config.GetDB()
	user, err := database.GetUserByEmail(db, claims.Email)
	if err != nil {
		// The address is not logged: it is caller-supplied on a path reachable without a
		// session, and nobody should be able to choose what goes into the log.
		log.Printf("[AUTH] rejecting request for an unresolvable session on %s: %q", c.Path(), err.Error())
		return unauthorized(c, "Invalid token")
	}

	// A token issued before the account's credentials were rotated is no longer valid. This is
	// what makes signing out and changing a password actually end other sessions: both
	// increment users.token_version, which leaves every token carrying an older value inert.
	if claims.TokenVersion != user.TokenVersion {
		return unauthorized(c, "Session expired")
	}

	c.Locals("user_id", user.ID)
	c.Locals("user_email", user.Email)
	c.Locals("user", user)

	return c.Next()
}
