-- SPDX-FileCopyrightText: The OpenArtifact Authors
--
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- A docker proxy keeps its images in proxy_cache_entries ("<image>/manifests/<ref>",
-- blob_key = the hex of the manifest digest), not in docker_tags and
-- docker_manifests. A scan of such an image is recorded under the digest, so
-- artifact_ref_is_live took it for a purged one and its findings were never
-- listed. A cached manifest is live, and not untagged: a proxy has no tags of its
-- own. Both probes use idx_proxy_cache_blob_key.
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION public.artifact_ref_is_live(p_repository_id uuid, p_artifact_path text)
RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE
AS $$
    SELECT CASE
        WHEN p_artifact_path ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$' THEN
            EXISTS (SELECT 1 FROM public.package_files f
                    WHERE f.id = p_artifact_path::uuid AND f.repository_id = p_repository_id AND f.deleted_at IS NULL)
            OR EXISTS (SELECT 1 FROM public.docker_tags t
                       WHERE t.id = p_artifact_path::uuid AND t.repository_id = p_repository_id AND t.deleted_at IS NULL)
            OR EXISTS (SELECT 1 FROM public.proxy_cache_entries c
                       WHERE c.id = p_artifact_path::uuid AND c.repository_id = p_repository_id)
        WHEN p_artifact_path ~ '^sha256:[0-9a-f]{64}$' THEN
            EXISTS (SELECT 1 FROM public.docker_tags t
                    WHERE t.repository_id = p_repository_id AND t.manifest_digest = p_artifact_path AND t.deleted_at IS NULL)
            OR EXISTS (SELECT 1 FROM public.docker_manifests m
                       WHERE m.repository_id = p_repository_id AND m.digest = p_artifact_path AND m.deleted_at IS NULL)
            OR EXISTS (SELECT 1 FROM public.proxy_cache_entries c
                       WHERE c.repository_id = p_repository_id AND c.blob_key = substr(p_artifact_path, 8)
                         AND c.cache_key LIKE '%/manifests/%')
            OR NOT EXISTS (SELECT 1 FROM public.repositories r WHERE r.id = p_repository_id AND r.format = 'docker')
        ELSE true
    END
$$;

COMMENT ON FUNCTION public.artifact_ref_is_live(uuid, text) IS 'True while the artifact of an artifact_refs row (package file, cache entry, docker tag, or digest of a stored or cached manifest) is neither trashed nor purged; name@version paths are always live';

CREATE OR REPLACE FUNCTION public.docker_artifact_is_untagged(p_repository_id uuid, p_artifact_path text)
RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE
AS $$
    SELECT p_artifact_path ~ '^sha256:[0-9a-f]{64}$'
       AND NOT EXISTS (SELECT 1 FROM public.docker_tags t
                       WHERE t.repository_id = p_repository_id AND t.manifest_digest = p_artifact_path AND t.deleted_at IS NULL)
       AND NOT EXISTS (SELECT 1
                       FROM public.docker_manifest_refs ref
                       JOIN public.docker_manifests idx ON idx.id = ref.manifest_id AND idx.deleted_at IS NULL
                       JOIN public.docker_tags t ON t.repository_id = idx.repository_id AND t.manifest_digest = idx.digest
                            AND t.deleted_at IS NULL
                       WHERE ref.repository_id = p_repository_id AND ref.kind = 'manifest' AND ref.digest = p_artifact_path)
       AND NOT EXISTS (SELECT 1 FROM public.proxy_cache_entries c
                       WHERE c.repository_id = p_repository_id AND c.blob_key = substr(p_artifact_path, 8)
                         AND c.cache_key LIKE '%/manifests/%')
$$;

COMMENT ON FUNCTION public.docker_artifact_is_untagged(uuid, text) IS 'True for a manifest digest of a docker repository that no live tag points to, neither directly nor through a tagged index; never for a manifest a proxy has cached';
