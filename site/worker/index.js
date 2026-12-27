// Serves the Hugo build (./public) as Workers static assets. wrangler.jsonc
// sets run_worker_first, so every request passes through here: www → apex,
// cache headers and security headers.

const SECURITY_HEADERS = {
  "Strict-Transport-Security": "max-age=31536000; includeSubDomains",
  "Content-Security-Policy":
    "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'; upgrade-insecure-requests",
  "X-Content-Type-Options": "nosniff",
  "Referrer-Policy": "strict-origin-when-cross-origin",
};

// Hugo puts a content hash in the stylesheet's name (`.<64 hex>.css`), so its
// URL changes whenever its content does and browsers may keep it for a year.
const FINGERPRINTED = /\.[0-9a-f]{32,64}\.css$/i;

// Fonts in static/fonts/ keep their names, but they change
// rarely: let browsers keep them for 30 days instead of asking every visit.
// Give a changed font file a new name.
const LONG_LIVED = /^\/fonts\/.+\.woff2$/i;

export default {
  async fetch(request, env) {
    const url = new URL(request.url);

    if (url.hostname.startsWith("www.")) {
      url.hostname = url.hostname.slice(4);
      return Response.redirect(url.toString(), 301);
    }

    const response = await env.ASSETS.fetch(request);
    return withHeaders(response, url.pathname);
  },
};

function withHeaders(original, pathname) {
  const response = new Response(original.body, original);
  const headers = response.headers;

  if (/^text\/html/i.test(headers.get("Content-Type") || "")) {
    headers.set("Cache-Control", "public, max-age=0, must-revalidate");
  } else if (response.ok || response.status === 304) {
    if (FINGERPRINTED.test(pathname)) {
      headers.set("Cache-Control", "public, max-age=31536000, immutable");
    } else if (LONG_LIVED.test(pathname)) {
      headers.set("Cache-Control", "public, max-age=2592000");
    }
  }

  for (const [name, value] of Object.entries(SECURITY_HEADERS)) {
    headers.set(name, value);
  }
  return response;
}
