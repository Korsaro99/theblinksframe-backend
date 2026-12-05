# Production smoke test

A functional test of the live shop, run from a Mac against `https://api.theblinksframes.com` and
`https://theblinksframes.com`, through Cloudflare and the tunnel, the way a visitor reaches it.
Repeat it after each release and record the date and result at the bottom.

It **writes to the production database**: a TEST brand and product, and orders that are then
cancelled. Cancelled orders don't count in the dashboard figures, but they stay in the orders list
and take order numbers.

## Results

### 2026-12-02 (first run)

Backend `d7d9264`, frontend `bca0095`, a fresh database. **Everything built works; four things
block the launch, and a fifth was fixed during the run** (below).

| Area | Checked | Result |
| --- | --- | --- |
| Public | health; menu, brands, products, delivery zones; tracking an unknown order is 404 | Pass |
| CORS | preflight from `https://theblinksframes.com` allowed with credentials and `Idempotency-Key`; any other origin gets 403 | Pass |
| Auth | login; cookies `HttpOnly`, `Secure`, scoped to `.theblinksframes.com` (refresh cookie only on `/api/v1/auth/refresh`); `me`; a mutating admin request without `X-CSRF-Token` gets 403 `CSRF_INVALID`; refresh; logout ends the session (`me` and `refresh` then 401); wrong password 401 with one message for every cause; admin without a session 401 | Pass |
| Admin reads | brands, products, orders, pipeline, riders, all five analytics endpoints | Pass |
| Catalogue admin | create brand; duplicate brand 409; invalid product 422 with field errors; create a draft; draft not public (404); stocktake to 2 shows `LOW`, back to 10 `IN_STOCK` | Pass |
| Publishing | publishing without a cover photo is refused (422, "Add a cover photo before publishing."); the photo upload answers 503 `MEDIA_UNAVAILABLE` | Works as designed, but **blocks the launch** (1) |
| WhatsApp order, paid | created PAID; stock 10 → 9; the same `Idempotency-Key` returns the same order; PACKED → READY_FOR_PICKUP → DELIVERED with `allowedTransitions` right at each step; an illegal move is 409 `TRANSITION_NOT_ALLOWED`; undo reverses the newest step; events recorded | Pass |
| Shop sale, cash | recorded straight as DELIVERED; agreed price 120 kept beside the list price 150; stock down by 2 | Pass |
| WhatsApp order, unpaid | AWAITING_PAYMENT with stock unchanged; confirm-payment makes it PAID and takes stock | Pass |
| Website order | a draft product is refused (409 `PRODUCT_UNAVAILABLE`, with the field); a delivery quote without a zone is 422 | Pass |
| Tracking | right order number and phone returns the order and no phone number; a wrong phone is 404 | Pass |
| Analytics | with three paid orders (150 + 240 + 150): revenue GH₵540, 3 paid orders, split by source, best sellers and brand sales right; after cancelling all three: revenue 0, pipeline empty | Pass |
| Cancel and undo | cancelling from READY_FOR_PICKUP, PAID, and DELIVERED after an undo; stock back to exactly 10; undoing a payment is refused (409, "A payment can't be undone. Cancel the order instead.") | Pass |
| Online payment | payments are off (provider OPEN); the API answers 502 `PROVIDER_ERROR`, but **the visitor gets Cloudflare's own `error code: 502` text** | Issue (6) |
| Headers | `http://` redirects to `https://`; no security headers on the site or the API | Issue (7) |

### Findings

**Before launch (blocking):**

1. **Nothing can be put on sale.** Publishing needs a cover photo, and photo uploads are off
   because the media buckets aren't set up (`MEDIA_STORE` empty). Fix: `deploy/README.md`, "Media".
2. **Delivery is impossible.** Production has no delivery zones, and the API has no endpoint to add
   them (the zones in development come from `make seed`, which refuses to run in production). Pickup
   works. There are no riders either, and also no endpoint for them. Fix: decide the zones and fees
   with the client, then add them with a migration or a small admin endpoint (strong-model work:
   delivery prices are money).
3. **The owner can't log in from a browser.** The password stored at setup begins with an invisible
   Escape character (shown as `^[` by `cat -A`): a key pressed at the hidden prompt was kept. The API
   login works with the exact stored value; nobody can type it. Fix: reset the owner, typing the
   password twice (below). Worth adding: the config check refusing control characters in
   `OWNER_BOOTSTRAP_PASSWORD`, so this fails at startup instead of at the first login.
4. **Backups are not set up** (`docs/SECURITY.md` §4).
5. **The storefront couldn't reach the API from the browser** (the API address was baked in with
   quote marks around it, so every browser call went to the site itself and got 404). **Fixed** in
   the frontend's `Dockerfile` (`bca0095`) and deployed; the login request then reached the API.

**Should fix:**

6. **Cloudflare replaces the API's 502 responses with its own text.** The pay endpoint answers
   `502 PROVIDER_ERROR` with a problem+json body when the provider is off or unreachable, but the
   browser receives `error code: 502` as plain text, so the storefront can't show "order on
   WhatsApp". A 503 passed through unchanged (the media upload). Fix: answer 503 when payments are
   off or the provider is down (a spec change, needs the developer's OK). To confirm on the VM:
   `sudo docker compose logs api | grep 'payment provider unavailable' | tail -2`.
7. **No security headers.** Neither the site nor the API sends `Strict-Transport-Security`,
   `X-Content-Type-Options: nosniff` or a framing rule (`X-Frame-Options` or CSP `frame-ancestors`),
   so another site could show `/admin` inside a frame and trick a click (clickjacking). Fix: HSTS in
   Cloudflare (**SSL/TLS → Edge Certificates**), the others as response headers in the API and the
   Angular server, or a Cloudflare response-header rule.

**Minor:**

8. The upload's 503 says "Please try again in a minute" even when uploads are switched off by
   configuration, where waiting won't help.

### Test data left in production

| What | Details |
| --- | --- |
| Brand | `TEST Smoke Brand` (`test-smoke-brand`) |
| Product | `TEST Smoke Aviator`, DRAFT, stock 10, GH₵150 |
| Orders | #1001 (WhatsApp, paid MTN `TEST-SMOKE-1`), #1002 (shop, cash, 2 × GH₵120), #1003 (WhatsApp, paid TELECEL `TEST-SMOKE-2`), all CANCELLED, private note "Smoke test" |
| Customers | `TEST Customer` (0200000001), `TEST Walk-in` (0200000003): made-up numbers |

The first real order will be #1004. The brand can be deleted in the admin once the product is
deleted; the orders stay (orders are never deleted).

## After the run: reset the owner

The run used the owner's password, so change it. There is no change-password endpoint yet, so it
is the owner reset. Deleting the owner also deletes all its sessions (`ON DELETE CASCADE`), and the
"done by" on its order events becomes empty (`ON DELETE SET NULL`). On the VM:

```bash
cd ~/the-blinks/prod && sudo docker compose exec postgres psql -U blinks -d blinks -c "DELETE FROM staff_users WHERE role = 'OWNER'"
```

```bash
cd ~/the-blinks/prod && sed -i '/^OWNER_BOOTSTRAP_/d' .env && read -r -p 'Owner name: ' n && read -r -p 'Owner phone (e.g. 0241234567): ' p && read -rs -p 'Owner password (12 to 72 characters): ' pw && echo && read -rs -p 'Same password again: ' pw2 && echo && if [ "$pw" != "$pw2" ]; then echo 'Passwords differ: nothing saved'; elif printf '%s' "$pw" | LC_ALL=C grep -q '[[:cntrl:]]'; then echo 'Contains a control character (a stray key?): nothing saved'; elif [ ${#pw} -lt 12 ] || [ ${#pw} -gt 72 ]; then echo 'Wrong length: nothing saved'; else (umask 077; printf "OWNER_BOOTSTRAP_NAME=%s\nOWNER_BOOTSTRAP_PHONE=%s\nOWNER_BOOTSTRAP_PASSWORD='%s'\n" "$n" "$p" "$pw" >> .env) && echo saved; fi; unset pw pw2
```

```bash
sudo docker compose up -d postgres migrate api web tunnel && sudo docker compose logs --tail 5 api | grep -i owner
```

Log in at `https://theblinksframes.com/admin` in a browser, then take the password off the disk:

```bash
sed -i '/^OWNER_BOOTSTRAP_/d' .env && sudo docker compose up -d postgres migrate api web tunnel
```

(Name the services while backups aren't set up; deploy/README.md, "Starting before backups are set
up".)

## How to run it

Needs `curl` and `jq` (both on macOS). Save the helpers below as `lib.sh` in an empty folder outside
any git repository; they keep the cookie jar and CSRF token next to them. Then, in that folder, put
the login in the environment without it showing on screen or in shell history:

```bash
source lib.sh && read -r -p 'Owner phone: ' BLINKS_PHONE && read -rs -p 'Owner password: ' BLINKS_PW && echo && export BLINKS_PHONE BLINKS_PW
```

`req METHOD PATH [JSON] [curl options]` prints the status and leaves the body in `last.json`;
`j` runs `jq` on it; `check NAME EXPECTED ACTUAL` prints PASS or FAIL.

```bash
API=https://api.theblinksframes.com/api/v1
DIR=$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" && pwd)
JAR=$DIR/cookies.txt CSRF_FILE=$DIR/csrf.txt OUT=$DIR/last.json

req() {
  local m=$1 p=$2 body=${3:-}; shift 3 2>/dev/null || shift $#
  local csrf=""; [ -f "$CSRF_FILE" ] && csrf=$(cat "$CSRF_FILE")
  local args=(-s -o "$OUT" -w '%{http_code}' -X "$m" -b "$JAR" -c "$JAR" -H 'Origin: https://theblinksframes.com')
  [ -n "$csrf" ] && args+=(-H "X-CSRF-Token: $csrf")
  [ -n "$body" ] && args+=(-H 'Content-Type: application/json' --data-binary "$body")
  curl "${args[@]}" "$@" "$API$p"
}
login() { # the password goes through stdin, never the command line
  rm -f "$JAR" "$CSRF_FILE"; local code
  code=$(jq -n --arg l "$BLINKS_PHONE" --arg p "$BLINKS_PW" '{login:$l,password:$p}' |
    curl -s -o "$OUT" -w '%{http_code}' -c "$JAR" -H 'Content-Type: application/json' --data-binary @- "$API/auth/login")
  [ "$code" = 200 ] && jq -r .csrfToken "$OUT" > "$CSRF_FILE"; echo "$code"
}
j() { jq -c "$@" "$OUT"; }
check() { if [ "$2" = "$3" ]; then echo "PASS  $1 ($3)"; else echo "FAIL  $1: expected $2, got $3"; fi; }
```

The steps, in order (each line of the results table above is one group):

1. **Public:** `check health 200 "$(req GET /catalog/menu)"`, the same for `/catalog/brands`,
   `/catalog/products`, `/delivery/zones`; `req POST /orders/track '{"number":999999,"phone":"0200000001"}'` is 404.
2. **CORS:** `curl -s -o /dev/null -D - -X OPTIONS -H 'Origin: https://theblinksframes.com' -H 'Access-Control-Request-Method: POST' $API/admin/orders`
   shows `access-control-allow-origin: https://theblinksframes.com`; with `Origin: https://evil.example` it's 403.
3. **Auth:** `login` is 200; a `POST /admin/brands` without the CSRF header is 403; `req POST /auth/refresh`
   is 200 (save its `csrfToken` to `csrf.txt`).
4. **Catalogue:** create `TEST Smoke Brand`, then a DRAFT product with stock 10 (or reuse them: a second
   run gets 409 for the brand, which is itself a check); `PATCH {"stock":2}` shows `LOW`, then back to 10.
5. **Orders:** with an `Idempotency-Key` header each: a paid WhatsApp pickup order (send it twice with the
   same key), walk it through `allowedTransitions`, undo once; a SHOP sale paid CASH; an unpaid WhatsApp
   order, then `confirm-payment`. Check `stock` after each.
6. **Analytics:** `GET /admin/analytics/summary?period=TODAY` matches the paid orders.
7. **Clean up:** cancel every test order (undo a DELIVERED one first); stock is back where it started;
   the summary is back to what it was before.
8. **Logout:** `req POST /auth/logout` is 204; `GET /auth/me` and `POST /auth/refresh` are then 401.

Use made-up customer numbers (`0200000001` and so on), put "TEST" in every name and "Smoke test" in
every private note, and delete the folder afterwards (it holds a session cookie until logout).

## Run log

| Date | Backend | Frontend | Result |
| --- | --- | --- | --- |
| 2026-12-02 | `d7d9264` | `bca0095` | Built features pass; launch blocked by findings 1 to 4 |
