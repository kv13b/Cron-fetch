import { useEffect, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { fetchCompanyJobs } from '../services/jobsService'
import type { CompanyJobs } from '../services/jobsService'
import { useAppSelector } from '../store/hooks'

const relativeTime = new Intl.RelativeTimeFormat('en', { numeric: 'auto' })

function timeAgo(iso: string) {
  const minutes = Math.round((Date.now() - new Date(iso).getTime()) / 60_000)
  if (minutes < 1) return 'just now'
  if (minutes < 60) return relativeTime.format(-minutes, 'minute')
  if (minutes < 24 * 60) return relativeTime.format(-Math.round(minutes / 60), 'hour')
  return relativeTime.format(-Math.round(minutes / (24 * 60)), 'day')
}

// Open jobs at one tracked company that match its saved filters: those saved by
// the last sync, or read from its career site with Refresh.
function CompanyJobsPage() {
  const { id = '' } = useParams()
  const token = useAppSelector((s) => s.auth.token)
  const [data, setData] = useState<CompanyJobs | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [refreshing, setRefreshing] = useState(false)

  useEffect(() => {
    let cancelled = false
    fetchCompanyJobs(token, id)
      .then((d) => {
        if (!cancelled) setData(d)
      })
      .catch((e: Error) => {
        if (!cancelled) setError(e.message)
      })
    return () => {
      cancelled = true
    }
  }, [token, id])

  const refresh = () => {
    setRefreshing(true)
    setError(null)
    fetchCompanyJobs(token, id, true)
      .then(setData)
      .catch((e: Error) => setError(e.message))
      .finally(() => setRefreshing(false))
  }

  return (
    <section className="dashboard">
      <div className="container">
        <Link to="/dashboard" className="back-link">
          ← Back to dashboard
        </Link>

        {error && !data ? (
          <div className="card">
            <h2>Couldn't load jobs</h2>
            <p className="alert alert--error" role="alert">
              {error}
            </p>
          </div>
        ) : !data ? (
          <div className="card" role="status">
            <p>
              <span className="spinner" aria-hidden="true" /> Loading jobs… The first time, we
              read the career page itself, which can take up to 30 seconds for large sites.
            </p>
          </div>
        ) : (
          <>
            <div className="dashboard__top-bar">
              <div>
                <h1>{data.company}</h1>
                <p>
                  {data.total_matched} of {data.total_scanned} open jobs match your filters.
                  {data.updated_at && ` Updated ${timeAgo(data.updated_at)}.`}
                </p>
              </div>
              <button
                type="button"
                className="btn btn--secondary"
                onClick={refresh}
                disabled={refreshing}
              >
                {refreshing ? 'Refreshing…' : 'Refresh'}
              </button>
            </div>

            {refreshing && (
              <p className="alert alert--info" role="status">
                Reading the career page. Large sites can take up to 30 seconds.
              </p>
            )}
            {error && (
              <p className="alert alert--error" role="alert">
                {error}
              </p>
            )}

            {data.warnings?.map((w) => (
              <p key={w} className="alert alert--info">
                {w}
              </p>
            ))}

            {data.jobs.length === 0 ? (
              <div className="card empty-state">
                <h2>No matching jobs right now</h2>
                <p>Try widening this company's roles or locations.</p>
                <Link to="/dashboard" className="btn btn--secondary">
                  Back to dashboard
                </Link>
              </div>
            ) : (
              <ul className="card job-list">
                {data.jobs.map((job) => (
                  <li key={job.id} className="job-list__item">
                    <div>
                      <h3>{job.title}</h3>
                      <p>
                        {job.location || 'Location not listed'}
                        {job.experience && ` · ${job.experience}`}
                      </p>
                    </div>
                    <a
                      href={job.url}
                      target="_blank"
                      rel="noreferrer"
                      className="btn btn--primary btn--sm"
                    >
                      View job ↗
                    </a>
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      </div>
    </section>
  )
}

export default CompanyJobsPage
