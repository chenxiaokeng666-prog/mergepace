# The website (mergepace.com)

The website is the page people see before they sign in: what Mergepace is,
the problem it solves, how it works, and one filled **Get started with
GitHub** button (the header keeps an outlined **Sign in** for people who
already use it; on a phone the header is the logo and **Get started**).
**Compare** ends with the same button and a link to how it works. **Quick start** is the six steps to a first merged agent change, ending with the same button and a link to the full guide in Help. The app stays at `app.mergepace.com`.

It is plain files in [`site/`](../site/): `index.html`, `compare.html`, `quickstart.html`,
`404.html` (unknown paths answer 404 with it), `style.css`, `today.svg`, the icon, `logo.png`,
`robots.txt`, `sitemap.xml` (list a new page there when you add one) and
`_headers`. There is no build step, no script and no tracking, and the
page loads nothing from other sites (`_headers` sets a policy that blocks it,
and `go test ./site/` checks it).

Cloudflare Pages serves it for free, straight from GitHub: every push to
`main` that changes `site/` goes live, and each pull request gets a preview
link.

## Put it online (once)

You need a Cloudflare account (the free plan is enough) and admin access to
the `mergepace` organization on GitHub.

1. In Cloudflare, open **Workers & Pages → Create → Pages → Connect to Git**.
   Install the Cloudflare Pages GitHub app when it asks, on the `mergepace`
   organization, for the `mergepace/mergepace` repository only. It works with
   a private repository.
2. Pick `mergepace/mergepace` and fill in:
   - **Production branch:** `main`
   - **Framework preset:** None
   - **Build command:** leave it empty
   - **Build output directory:** `site`

   Then **Save and Deploy**. The site is now at `https://<project>.pages.dev`.
3. Open the project's **Custom domains → Set up a custom domain**, type
   `mergepace.com` and follow the steps. If the domain's DNS is already on
   Cloudflare, it adds the record for you; otherwise it shows the one record
   to add at your DNS provider. Leave `app.mergepace.com` pointing at the app.

That's all: no API token and no GitHub Actions workflow.

## Change the page

Edit the files in `site/` and open a pull request. Open `site/index.html` in a
browser to see it, or use the preview link Cloudflare adds to the pull
request. Keep it to files in `site/`: no scripts, fonts, images or styles from
other sites.

`today.svg` is the picture under the hero. It is drawn from the app's Today page
(`docs/design/ui/mockups/after-launch/Today.dc.html`), with example rows only:
no customer names, counts or times. Redraw it when that page changes a lot.
`go test ./site/` checks that it has no script, no link to another site and
an alt text on the page.

`logo.png` is the mark as a 512 × 512 picture, drawn from `favicon.svg` with
square corners. It is the GitHub App's logo: GitHub doesn't let code set it, so
when the mark changes, the App's owner uploads the new file under the App's
**Display information** on GitHub.
