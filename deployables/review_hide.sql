-- Runtime statement. Never create a policy, change the approver or publish.
WITH hidden AS (
 UPDATE deployables_review_policy SET display=false
 WHERE account_id=$1 AND site_id=$2 AND store_id=$3 AND display AND approver=$4
   AND xmin::text=$5
 RETURNING account_id,site_id,store_id
)
INSERT INTO deployables_review_policy_changes(account_id,site_id,store_id,actor,action)
SELECT account_id,site_id,store_id,$6,'hideReviews' FROM hidden
