import { request } from './api'

export interface Job {
  id: string
  title: string
  location: string
  url: string
  // Stated experience range, e.g. "3-5 years", when the listing gives one.
  experience?: string
}

export interface CompanyJobs {
  company: string
  total_scanned: number
  total_matched: number
  warnings?: string[]
  // When the career site was read; null if that isn't known.
  updated_at: string | null
  jobs: Job[]
}

const inFlight = new Map<string, Promise<CompanyJobs>>()

// Quick when the last sync's jobs are recent. Otherwise, or with refresh, the
// career site is read live, which can take 10+ seconds for big sites. Asking
// again meanwhile shares that read: a second one can get us blocked by the site.
export const fetchCompanyJobs = (token: string | null, companyId: string, refresh = false) => {
  const path = `/companies/${encodeURIComponent(companyId)}/jobs${refresh ? '?refresh=true' : ''}`
  let read = inFlight.get(path)
  if (!read) {
    read = request<CompanyJobs>(path, { token }).finally(() => inFlight.delete(path))
    inFlight.set(path, read)
  }
  return read
}
