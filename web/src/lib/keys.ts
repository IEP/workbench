/** Whether shortcuts use ⌘ (Apple) rather than Ctrl. Key handlers accept either; this only picks what hints show. */
export const isApple = /Mac|iPhone|iPad/.test(navigator.userAgent)

/** The modifier to show in shortcut hints: ⌘ on Apple, Ctrl elsewhere. */
export const modKey = isApple ? '⌘' : 'Ctrl'

/** A shortcut hint with the platform's modifier: ⌘K on Apple, Ctrl+K elsewhere. */
export const shortcut = (key: string) => (isApple ? `⌘${key}` : `Ctrl+${key}`)
