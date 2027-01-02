# rootcellar.dk

The front page of [rootcellar.dk](https://rootcellar.dk/), in Danish. Hugo builds it and a small Cloudflare Worker serves it, the same way as Tommy's other sites.

- **Text:** `layouts/home.html`. Keep it in step with [the design](../docs/design.md) and update "Så langt er vi" and its date when a stage is done. "På den længere bane" follows the order in the ROOT document "Implementation plan".
- **Drawing:** `layouts/_partials/scene.html`. The shelves show the retention rule.
- **Styles:** `assets/css/main.css`. The CSP in `worker/index.js` blocks inline scripts and styles.
- **Fonts:** Gabarito and Figtree, in `static/fonts/`. Browsers keep them for 30 days, so give a changed font file a new name.
- **Pictures of the app:** `static/app/`, in light and dark, with invented data. When the window looks different, run `node site/scripts/app-pictures.cjs <folder>` from the root of the repo, which needs Playwright, and save the PNG files as WebP with the same names (quality 82).
- **Link preview:** `static/og.png` is a 1200 × 630 screenshot of the top of the page. It leaves out the status text and the GitHub link, so only take a new one when the heading, the lead or the drawing changes.

## Run it

```sh
hugo server                          # preview while editing
hugo --minify && wrangler dev        # through the Worker, as in production
hugo --minify && scripts/smoke-test.sh production
```

The Hugo and wrangler versions are pinned in `.github/workflows/site.yml`.

## Deploy

`.github/workflows/site.yml` only runs when the site or the workflow changes. Pull requests build and test but never deploy. A merge to `main` deploys the production Worker `rootcellar` and the staging Worker `rootcellar-staging`, which search engines are told to skip.

This needs two GitHub environments, each with the secret `CLOUDFLARE_API_TOKEN` (Workers Scripts: Edit):

- `cloudflare`, limited to `main`
- `cloudflare-staging`, with a required reviewer

`rootcellar.dk` and `www.rootcellar.dk` are attached to the production Worker as Custom Domains in the Cloudflare dashboard. The Worker sends `www` to the apex.
