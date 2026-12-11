// Absolute timestamps always use a 24-hour clock: AM/PM is easy to misread
// in operational tables such as scheduled sync runs. `h23` (not `hour12:
// false`) avoids engines rendering midnight as "24:00".
export function formatDateTime(
  value: string | number | Date,
  fallback = typeof value === 'string' ? value : '',
  options: Intl.DateTimeFormatOptions = {},
  locale?: string,
): string {
  const date = value instanceof Date ? value : new Date(value)
  if (Number.isNaN(date.getTime())) return fallback
  return date.toLocaleString(locale, { ...options, hourCycle: 'h23' })
}
