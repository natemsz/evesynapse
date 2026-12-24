-- The stored pages of public and shared fits hold figures from before ships
-- had modes and structures could be fitted. A page with no stamp stays up
-- until the worker builds it again.
UPDATE public_fit_pages SET sde_stamp = '';
