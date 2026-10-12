-- Demo SIS: the Diaphora collection "sis" (Postgres) that the plans read and write.
-- Run once to create it; run again to reset every student to the start of the demo.
-- Replace demo@example.com with an inbox you can read: nudges are sent there.

DROP TABLE IF EXISTS checklist_items;
DROP TABLE IF EXISTS students;

CREATE TABLE students (
    student_id         text PRIMARY KEY,
    first_name         text NOT NULL,
    last_name          text NOT NULL,
    email              text NOT NULL,
    program            text NOT NULL,
    registered_credits numeric NOT NULL DEFAULT 0,  -- set by the (separate) registration system
    holds              text[]  NOT NULL DEFAULT '{}',
    enrollment_status  text                          -- written by the workflow: enrolled, declined, not_enrolled
);

CREATE TABLE checklist_items (
    student_id     text NOT NULL REFERENCES students,
    item           text NOT NULL,                    -- transcript, financial_aid, orientation
    state          text NOT NULL DEFAULT 'missing',  -- missing, complete, waived
    due_date       timestamptz NOT NULL,
    office_contact text NOT NULL,
    PRIMARY KEY (student_id, item)
);

-- One student per demo scenario. The document scenarios (bad upload, unclear upload) now depend on
-- the file you upload, since review-document is live; these students just start with a missing transcript.
INSERT INTO students (student_id, first_name, last_name, email, program, registered_credits) VALUES
    ('SMOOTH1',     'Ana',    'Lopez',   'demo@example.com', 'Biology BS',          12),  -- everything done: enrolled
    ('NODEP1',      'Ben',    'Carter',  'demo@example.com', 'History BA',          0),   -- never pays: declined
    ('TRANSCRIPT1', 'Chloe',  'Nguyen',  'demo@example.com', 'Computer Science BS', 15),  -- transcript missing: nudged, escalated
    ('BADDOC1',     'Dev',    'Patel',   'demo@example.com', 'Economics BA',        12),  -- upload an unofficial transcript, then an official one
    ('UNCLEAR1',    'Elena',  'Rossi',   'demo@example.com', 'Nursing BSN',         14),  -- upload a blurry scan: Registrar decides
    ('NOCRED1',     'Farah',  'Haddad',  'demo@example.com', 'Mathematics BS',      0);   -- all done, but no credits at census

INSERT INTO checklist_items (student_id, item, state, due_date, office_contact)
SELECT s.student_id, i.item,
       CASE WHEN i.item = 'transcript' AND s.student_id IN ('TRANSCRIPT1', 'BADDOC1', 'UNCLEAR1')
            THEN 'missing' ELSE 'complete' END,
       now() + interval '30 days',
       i.office_contact
FROM students s
CROSS JOIN (VALUES
    ('transcript',    'registrar@example.edu'),
    ('financial_aid', 'finaid@example.edu'),
    ('orientation',   'orientation@example.edu')
) AS i(item, office_contact);
