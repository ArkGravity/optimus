# Optimus brand mark

`web/public/optimus-logo.svg` is the source mark, used by the sidebar, login page
and browser favicon. `web/public/optimus-logo.png` is a 256px export of the same
mark for the README and browsers without SVG favicon support; regenerate it
whenever the SVG changes.

The mark (2026-12-10) is a jade rounded tile holding an open white ring with a
mint node in the gap: the ring is the managed estate and the node is the next
resource being connected. It is hand-drawn SVG with three shapes and no text, so
it stays legible at 16px. It replaces the earlier generated blue/cyan mark.

| Element | Value |
| --- | --- |
| Tile | Jade `#0B8763`, 15/64 corner radius |
| Ring | White, 7/64 stroke, round caps, gap centered at 45° |
| Node | Mint `#7BE0B6` |

## Interface palette (2026-12-10)

The UI theme lives in `web/src/theme/brand.ts` and is applied through the root
Ant Design `ConfigProvider`:

| Role | Value | Use |
| --- | --- | --- |
| Jade (primary seed) | `#0B8763` | Buttons, links, selection, progress; white text keeps ~4.5:1 contrast |
| Forest ink | `#0F241D` | Light-mode sidebar surface |
| Mint | `#7BE0B6` | Selected sidebar entries and icons on dark surfaces |

The sidebar is always a dark surface (forest ink in light mode, the container
surface in dark mode). Its menu colors come from a nested `ConfigProvider` so
dropdown menus elsewhere keep regular surface colors. Custom styles read Ant
Design tokens through the `--ant-*` variables exported by `AppTheme.vue`; do not
hard-code light-only colors.

Ant Design derives grey-green light tints from a deep seed, so light mode pins
the primary tint tokens (`colorPrimaryBg` `#E8F6F0` and related values) in
`brand.ts`; dark mode keeps the generated palette.

Theme preference is Light, Dark or System; new browsers follow the operating
system and use English. Theme and language are chosen from the account menu at
the bottom of the sidebar.
