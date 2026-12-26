-- For a local Core with the API's demo data (db/seed/demo.sql). Adds the sample
-- lessons to three of its Runs, as revision 2, so that Core and search agree on
-- them. Safe to run again. Run it from the root of this repository, as the owner
-- of the database. Never run it on a Core with real data.
\set ON_ERROR_STOP on
\set ds `cat samples/data-structures.json`
\set py `cat samples/python-basics.json`
\set sg `cat samples/intro-signals.json`

BEGIN;
UPDATE run r
   SET revisions = r.revisions || jsonb_build_object(
         'rev_no', f.j -> 'rev_no',
         'note', 'Sample lessons for search',
         'item_ids', (SELECT jsonb_agg(i -> 'item_id' ORDER BY n) FROM jsonb_array_elements(f.j -> 'items') WITH ORDINALITY AS x(i, n)),
         'manifest', jsonb_build_object('items',
           (SELECT jsonb_agg(jsonb_build_object('item_id', i -> 'item_id', 'title', i -> 'title', 'kind', i -> 'kind',
                                                'path', (i ->> 'item_id') || '/', 'flags', i -> 'flags') ORDER BY n)
              FROM jsonb_array_elements(f.j -> 'items') WITH ORDINALITY AS x(i, n)))),
       current_rev = (f.j ->> 'rev_no')::int
  FROM (VALUES (:'ds'::jsonb), (:'py'::jsonb), (:'sg'::jsonb)) AS f(j)
 WHERE r.id = (f.j ->> 'run_id')::uuid
   AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(r.revisions) e WHERE e -> 'rev_no' = f.j -> 'rev_no');
COMMIT;
