import { isBizError } from '@/utils/http-error'
import { formatDateTime } from '@/utils/date-time'

/** The server's safe message for a business error, else the fallback. */
export function errorText(error: unknown, fallback: string): string {
  return isBizError(error) && error.message ? error.message : fallback
}

export function formatTime(iso?: string): string {
  return iso ? formatDateTime(iso) : '-'
}
