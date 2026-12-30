// El tema del lector, para el lector y para Perfil. «Como la app» es el de fábrica
// y sigue a la app, claro u oscuro. Se guarda como «light» con una marca aparte: una
// versión anterior de la web o del servidor no conoce la marca y abre en claro.
export const THEMES = [['app', 'Como la app'], ['light', 'Claro'], ['sepia', 'Sepia'], ['dark', 'Oscuro']]
const fixed = { light: ['#ffffff', '#1d1c1a', '#2f6f5e'], sepia: ['#f4ecd8', '#5b4636', '#8a5a2b'], dark: ['#121212', '#d7d4cd', '#6cc3a7'] }

export const themeOf = s => s.theme_app && s.theme === 'light' ? 'app' : s.theme
export const withTheme = theme => theme === 'app' ? { theme: 'light', theme_app: true } : { theme, theme_app: false }

// colorsOf da fondo, letra y enlaces, y si es oscuro.
export function colorsOf(theme) {
  if (theme !== 'app') {
    const [bg, fg, link] = fixed[theme] ?? fixed.light
    return { bg, fg, link, dark: theme === 'dark' }
  }
  const css = getComputedStyle(document.documentElement)
  const v = name => css.getPropertyValue(name).trim()
  return { bg: v('--bg'), fg: v('--text'), link: v('--accent'), dark: css.colorScheme === 'dark' }
}
