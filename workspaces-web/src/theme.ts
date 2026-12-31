import type { WatercolorThemeConfig } from '@zeturn/watercolor-core'

const greens = ['#f2f7f3', '#e3eee6', '#c6ddcc', '#a5c8af', '#83b191', '#598d6a', '#3c6b4c', '#284635', '#20392b', '#182d22', '#101e18']

export const themeConfig: WatercolorThemeConfig = {
  version: 2,
  tokens: { colors: { primary: Object.fromEntries([50, 100, 200, 300, 400, 500, 600, 700, 800, 900, 950].map((shade, index) => [shade, greens[index]])) } },
  modes: {
    light: { accent: greens[7], accentHover: greens[6], accentActive: greens[8], accentSubtle: greens[1], focusRing: greens[5] },
    dark: { accent: greens[3], accentHover: greens[2], accentActive: greens[4], accentSubtle: greens[8], onAccent: greens[10], focusRing: greens[4] },
  },
}
