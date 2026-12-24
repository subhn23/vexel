# Design system

The web UI follows Sutra UI, the kit Kavach is built on:
rectangles only, no shadows or gradients, hierarchy through tonal layers and hairlines,
IBM Plex Sans and Mono (SIL OFL, bundled in `internal/web/static/fonts`), accent `#0F62FE`.

- Tokens: `internal/web/static/admin/tokens.css` (light and dark)
- Components: `internal/web/static/admin/sutra.css`, loaded after each page's layout stylesheet

## White-label

The product is **Vexel**. Admins set the name, logo and primary colour under **Settings**; those override the
startup flags below. An organisation's name and logo appear only when configured:

```bash
TVCTRL_BRAND_NAME="Example Hospital" TVCTRL_BRAND_LOGO=/path/to/logo.svg go run ./cmd/server
```

The name is also the label authenticator apps show for newly enrolled accounts.
