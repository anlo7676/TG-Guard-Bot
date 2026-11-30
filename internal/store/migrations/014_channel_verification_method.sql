UPDATE verification_sessions AS v
JOIN group_settings AS g ON g.chat_id = v.chat_id
SET v.challenge_type = 'channel', v.question = '', v.answer_hash = SHA2(CONCAT(v.token, ':joined'), 256)
WHERE v.status = 'pending' AND g.settings->>'$.verification_channel_enabled' = 'true';

UPDATE group_settings
SET settings = JSON_SET(settings, '$.verification_type', 'channel')
WHERE settings->>'$.verification_channel_enabled' = 'true';

UPDATE group_settings
SET settings = JSON_REMOVE(settings, '$.verification_channel_enabled')
WHERE JSON_CONTAINS_PATH(settings, 'one', '$.verification_channel_enabled');
