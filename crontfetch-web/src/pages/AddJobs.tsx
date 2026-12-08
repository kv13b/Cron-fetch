import { useState, useEffect, useRef } from 'react';
import { useNavigate, useLocation } from 'react-router-dom';
import { useAppDispatch, useAppSelector } from '../store/hooks';
import { addCompany, updateCompany } from '../store/companies/companiesThunks';
import { findCareerPage, setCompanyLocation } from '../services/nearbyService';
import type { CareerPageSuggestion, TrackPrefill } from '../services/nearbyService';
import type { JobFilter } from '../types/filter';

// OpenStreetMap often stores bare domains ("saifpartners.com"), which the
// URL field would reject.
function withScheme(url: string): string {
  const u = url.trim();
  return u && !u.includes('://') ? `https://${u}` : u;
}

function careerHint(finding: boolean, s: CareerPageSuggestion | null, failed: boolean): string {
  if (finding) return "Looking for this company's career page…";
  if (failed) return "Couldn't look up the career page. Paste the link to its jobs page.";
  if (s?.found) return `Found automatically: ${s.how}. Check it's the right company before saving.`;
  if (s?.career_url) return "No job board found, so this is the company's website or careers page. Check it, or paste the link to its jobs page.";
  return "No career page found. Paste the link to the company's jobs page.";
}

function filterNote(f: JobFilter): string {
  let note = 'Roles, locations and experience are filled from your Jobs around me filter';
  if (f.experienceYears !== null) {
    note += ` (Max Exp ${Math.floor(f.experienceYears)}: jobs asking for up to your ${Math.floor(f.experienceYears)} years)`;
  }
  note += '.';
  if (f.interests.length > 0) note += " Areas of interest aren't a company filter, so they're left out.";
  return note + ' Change anything before saving.';
}

export default function AddJobs() {
  const navigate = useNavigate();
  const location = useLocation();
  const dispatch = useAppDispatch();
  const { loading, error } = useAppSelector((state) => state.companies);
  const token = useAppSelector((state) => state.auth.token);
  // The Jobs around me filter, copied into the form when tracking from there.
  const filter = useAppSelector((state) => state.filter.filter);

  // Check if an existing company was passed through router state for editing
  const existingCompany = location.state?.company || null;
  const isEditing = Boolean(existingCompany);
  // Set when arriving from "Track this company" on Jobs around me.
  const prefill: TrackPrefill | null = location.state?.prefill || null;

  const [name, setName] = useState('');
  const [careerUrl, setCareerUrl] = useState('');
  const [minExp, setMinExp] = useState('');
  const [maxExp, setMaxExp] = useState('');
  const [roles, setRoles] = useState('');
  const [locations, setLocations] = useState('');
  const [toast, setToast] = useState<string | null>(null);
  // Set when the server saved the company but can't read its career page.
  const [readWarning, setReadWarning] = useState<string | null>(null);
  // Career page lookup for Track: null until it answers.
  const [findingCareerPage, setFindingCareerPage] = useState(false);
  const [careerSuggestion, setCareerSuggestion] = useState<CareerPageSuggestion | null>(null);
  const [careerLookupFailed, setCareerLookupFailed] = useState(false);
  // Once the user types a career URL, a late lookup result mustn't replace it.
  const careerUrlTouched = useRef(false);

  // Pre-fill fields if we are editing an existing company
  useEffect(() => {
    if (isEditing && existingCompany) {
      setName(existingCompany.name || '');
      setCareerUrl(existingCompany.career_url || '');
      setMinExp(existingCompany.min_experience_years !== null ? String(existingCompany.min_experience_years) : '');
      setMaxExp(existingCompany.max_experience_years !== null ? String(existingCompany.max_experience_years) : '');
      setRoles(existingCompany.roles ? existingCompany.roles.join(', ') : '');
      setLocations(existingCompany.locations ? existingCompany.locations.join(', ') : '');
    } else if (prefill) {
      setName(prefill.name);
      setCareerUrl(withScheme(prefill.career_url));
      setRoles(filter.roles.join(', '));
      setLocations(filter.locations.join(', '));
      // The filter holds the user's own experience, so keep jobs that ask
      // for at most that much.
      setMinExp('');
      setMaxExp(filter.experienceYears !== null ? String(Math.floor(filter.experienceYears)) : '');
    }
    // filter is read once on arrival; later changes shouldn't overwrite edits.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isEditing, existingCompany, prefill]);

  // Arriving from Track: look for the company's job board in the background.
  useEffect(() => {
    if (!prefill) return;
    let cancelled = false;
    setFindingCareerPage(true);
    findCareerPage(token, prefill.name, prefill.career_url)
      .then((s) => {
        if (cancelled) return;
        setCareerSuggestion(s);
        if (s.career_url && !careerUrlTouched.current) setCareerUrl(s.career_url);
      })
      .catch(() => !cancelled && setCareerLookupFailed(true))
      .finally(() => !cancelled && setFindingCareerPage(false));
    return () => {
      cancelled = true;
    };
  }, [prefill, token]);

  const filledFromFilter =
    prefill !== null &&
    (filter.roles.length > 0 || filter.locations.length > 0 || filter.experienceYears !== null);

  useEffect(() => {
    if (toast) {
      const timer = setTimeout(() => {
        setToast(null);
      }, 3000);
      return () => clearTimeout(timer);
    }
  }, [toast]);

  const handleCancel = () => {
    navigate(prefill ? '/nearby' : '/dashboard');
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();

    const payload = {
      name,
      career_url: careerUrl,
      min_experience_years: minExp !== '' ? Number(minExp) : null,
      max_experience_years: maxExp !== '' ? Number(maxExp) : null,
      roles: roles ? roles.split(',').map((r) => r.trim()).filter(Boolean) : [],
      locations: locations ? locations.split(',').map((l) => l.trim()).filter(Boolean) : [],
    };

    setReadWarning(null);
    try {
      let warning: string | undefined;
      if (isEditing) {
        // Call PATCH /companies/{id} via updateCompany thunk
        const updated = (await dispatch(updateCompany({ id: existingCompany.id, payload })).unwrap()) as { warning?: string };
        warning = updated.warning;
        setToast('Company updated successfully');
      } else {
        // Call POST /companies via addCompany thunk
        const created = (await dispatch(addCompany(payload)).unwrap()) as { id: string; warning?: string };
        warning = created.warning;
        // Carry over the office location from the map so it shows as a
        // tracked pin straight away. The company is saved either way.
        if (prefill) {
          try {
            await setCompanyLocation(token, created.id, {
              office_address: prefill.office_address,
              lat: prefill.lat,
              lng: prefill.lng,
            });
          } catch (locErr) {
            console.error('Saved the company but not its office location:', locErr);
          }
        }
        setToast('Company added successfully');
        
        // Clear fields only when adding a new one
        setName('');
        setCareerUrl('');
        setMinExp('');
        setMaxExp('');
        setRoles('');
        setLocations('');
      }

      // Redirect back after a brief delay, longer when there's a warning to read.
      setReadWarning(warning ?? null);
      setTimeout(() => {
        navigate(prefill ? '/nearby' : '/dashboard');
      }, warning ? 8000 : 1000);
    } catch (err) {
      console.error('Failed to save company:', err);
    }
  };

  return (
    <section className="dashboard">
      <div className="container">
        <div className="dashboard__header">
          <h1>{isEditing ? 'Edit Tracked Company' : 'Track New Career Page'}</h1>
          <p>
            {isEditing
              ? 'Update your filters and configurations.'
              : prefill
                ? prefill.career_url
                  ? `Check the career page link for ${prefill.name}, then add it.`
                  : `OpenStreetMap has no website for ${prefill.name}. Paste its career page link to track it.`
                : 'Add a new career page to track job postings.'}
          </p>
        </div>

        {toast && (
          <div className="toast" style={{ marginBottom: '16px', padding: '10px', background: '#dcfce7', color: '#166534', borderRadius: '4px' }}>
            {toast}
          </div>
        )}

        {readWarning && (
          <p className="alert alert--error" role="alert" style={{ marginBottom: '16px' }}>
            {readWarning}
          </p>
        )}

        {error && (
          <div className="ac-error-banner" style={{ marginBottom: '16px' }}>
            {error}
          </div>
        )}

        <form onSubmit={handleSubmit} className="ac-form">
          <div className="ac-form-group">
            <label className="ac-form-label">Company Name *</label>
            <input
              type="text"
              required
              className="ac-form-input"
              placeholder="e.g. Mercedes-Benz"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>

          <div className="ac-form-group">
            <label className="ac-form-label">Career URL *</label>
            <input
              type="url"
              required
              className="ac-form-input"
              placeholder="https://jobs.mercedes-benz.com/"
              value={careerUrl}
              onChange={(e) => {
                careerUrlTouched.current = true;
                setCareerUrl(e.target.value);
              }}
            />
            {prefill && (
              <p className="ac-form-hint" aria-live="polite">
                {careerHint(findingCareerPage, careerSuggestion, careerLookupFailed)}
              </p>
            )}
          </div>

          {filledFromFilter && (
            <p className="ac-form-hint ac-form-hint--note">{filterNote(filter)}</p>
          )}

          <div className="ac-form-row">
            <div className="ac-form-group">
              <label className="ac-form-label">Min Exp (Years)</label>
              <input
                type="number"
                min="0"
                className="ac-form-input"
                placeholder="2"
                value={minExp}
                onChange={(e) => setMinExp(e.target.value)}
              />
            </div>
            <div className="ac-form-group">
              <label className="ac-form-label">Max Exp (Years)</label>
              <input
                type="number"
                min="0"
                className="ac-form-input"
                placeholder="6"
                value={maxExp}
                onChange={(e) => setMaxExp(e.target.value)}
              />
            </div>
          </div>

          <div className="ac-form-group">
            <label className="ac-form-label">Roles (comma separated)</label>
            <input
              type="text"
              className="ac-form-input"
              placeholder="software engineer, developer"
              value={roles}
              onChange={(e) => setRoles(e.target.value)}
            />
          </div>

          <div className="ac-form-group">
            <label className="ac-form-label">Locations (comma separated)</label>
            <input
              type="text"
              className="ac-form-input"
              placeholder="India, Remote"
              value={locations}
              onChange={(e) => setLocations(e.target.value)}
            />
          </div>

          <div className="ac-button-group">
            <button type="button" className="ac-btn-secondary" onClick={handleCancel}>
              Cancel
            </button>
            <button type="submit" className="ac-btn-primary" disabled={loading}>
              {loading ? 'Saving...' : isEditing ? 'Update Company' : 'Add Company'}
            </button>
          </div>
        </form>
      </div>
    </section>
  );
}