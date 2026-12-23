-- Companies such as Honeywell show Oracle's career site on their own domain.
-- Their page names the Oracle host and site only in its favicon links:
-- https://HOST.oraclecloud.com:443/hcmRestApi/CandidateExperience/siteFavicon/favicon-16x16.png?siteNumber=CX_1
UPDATE job_platforms
SET url_pattern = 'https://(?P<host>[A-Za-z0-9.-]+\.oraclecloud\.com)(?::443)?/(?:hcmUI/CandidateExperience/[A-Za-z-]+/sites/|hcmRestApi/CandidateExperience/siteFavicon/[A-Za-z0-9.-]+\?siteNumber=)(?P<site>[A-Za-z0-9_]+)',
    updated_at = now()
WHERE name = 'oracle';
