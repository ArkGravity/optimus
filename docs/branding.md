# Optimus brand mark

`web/public/optimus-logo.png` is the shared transparent PNG mark used in the sidebar,
login page and browser favicon. The interlocking blue and cyan O represents
coordinated infrastructure. Keep the same mark across these surfaces.

Generated with the built-in image generation tool on 2026-09-17 (no CLI/API
fallback). Final prompt:

> Use case: logo-brand. Create a single production-ready square logo icon for
> Optimus, a Kubernetes and infrastructure management console. A bold geometric
> O built from interlocking blue and cyan segments, conveying coordinated
> infrastructure. Flat crisp vector-like silhouette, no lettering, no wordmark,
> no shadows, no mockup, no fine detail. Centered symbol filling 85% of canvas,
> genuinely transparent background, strong contrast on both dark navy and white
> surfaces. Must remain recognizable as a tiny browser favicon. Save the
> generated asset for use in the project.

## Interface palette (2026-12-10)

The UI theme lives in `web/src/theme/brand.ts` and is applied through the root
Ant Design `ConfigProvider`:

| Role | Value | Use |
| --- | --- | --- |
| Jade (primary seed) | `#0B8763` | Buttons, links, selection, progress; white text keeps ~4.5:1 contrast |
| Forest ink | `#0F241D` | Light-mode sidebar and dashboard banner base |
| Mint | `#7BE0B6` | Selected sidebar entries and icons on dark surfaces |

The sidebar is always a dark surface (forest ink in light mode, the container
surface in dark mode). Its menu colors come from a nested `ConfigProvider` so
dropdown menus elsewhere keep regular surface colors. Custom styles read Ant
Design tokens through the `--ant-*` variables exported by `AppTheme.vue`; do not
hard-code light-only colors. The blue/cyan mark is unchanged.
