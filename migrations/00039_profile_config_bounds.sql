-- +goose Up
-- Keep migration 38 defaults; only expand the administrator's tuning range.
ALTER TABLE profile_config
 DROP CONSTRAINT profile_config_avatar_hours_check,
 DROP CONSTRAINT profile_config_longnick_hours_check,
 DROP CONSTRAINT profile_config_online_hours_check,
 DROP CONSTRAINT profile_config_qq_profile_hours_check,
 DROP CONSTRAINT profile_config_qzone_profile_hours_check,
 DROP CONSTRAINT profile_config_post_daily_limit_check,
 DROP CONSTRAINT profile_config_like_daily_limit_check,
 DROP CONSTRAINT profile_config_comment_daily_limit_check,
 DROP CONSTRAINT profile_config_delay_min_minutes_check,
 DROP CONSTRAINT profile_config_check,
 ADD CONSTRAINT profile_config_avatar_hours_check CHECK(avatar_hours>=1),
 ADD CONSTRAINT profile_config_longnick_hours_check CHECK(longnick_hours>=1),
 ADD CONSTRAINT profile_config_online_hours_check CHECK(online_hours>=1),
 ADD CONSTRAINT profile_config_qq_profile_hours_check CHECK(qq_profile_hours>=1),
 ADD CONSTRAINT profile_config_qzone_profile_hours_check CHECK(qzone_profile_hours>=1),
 ADD CONSTRAINT profile_config_post_daily_limit_check CHECK(post_daily_limit BETWEEN 1 AND 10),
 ADD CONSTRAINT profile_config_like_daily_limit_check CHECK(like_daily_limit BETWEEN 1 AND 50),
 ADD CONSTRAINT profile_config_comment_daily_limit_check CHECK(comment_daily_limit BETWEEN 1 AND 20),
 ADD CONSTRAINT profile_config_delay_min_minutes_check CHECK(delay_min_minutes>=0),
 ADD CONSTRAINT profile_config_check CHECK(delay_max_minutes>=delay_min_minutes AND delay_max_minutes<=120);

-- +goose Down
-- Restore values to the old range before restoring its constraints.
UPDATE profile_config SET
 avatar_hours=greatest(avatar_hours,168),
 longnick_hours=greatest(longnick_hours,72),
 online_hours=greatest(online_hours,6),
 qq_profile_hours=greatest(qq_profile_hours,72),
 qzone_profile_hours=greatest(qzone_profile_hours,336),
 post_daily_limit=1,
 like_daily_limit=greatest(1,least(like_daily_limit,15)),
 comment_daily_limit=greatest(1,least(comment_daily_limit,5)),
 delay_min_minutes=greatest(5,least(delay_min_minutes,40)),
 delay_max_minutes=greatest(5,least(40,greatest(delay_max_minutes,delay_min_minutes)));

ALTER TABLE profile_config
 DROP CONSTRAINT profile_config_avatar_hours_check,
 DROP CONSTRAINT profile_config_longnick_hours_check,
 DROP CONSTRAINT profile_config_online_hours_check,
 DROP CONSTRAINT profile_config_qq_profile_hours_check,
 DROP CONSTRAINT profile_config_qzone_profile_hours_check,
 DROP CONSTRAINT profile_config_post_daily_limit_check,
 DROP CONSTRAINT profile_config_like_daily_limit_check,
 DROP CONSTRAINT profile_config_comment_daily_limit_check,
 DROP CONSTRAINT profile_config_delay_min_minutes_check,
 DROP CONSTRAINT profile_config_check,
 ADD CONSTRAINT profile_config_avatar_hours_check CHECK(avatar_hours>=168),
 ADD CONSTRAINT profile_config_longnick_hours_check CHECK(longnick_hours>=72),
 ADD CONSTRAINT profile_config_online_hours_check CHECK(online_hours>=6),
 ADD CONSTRAINT profile_config_qq_profile_hours_check CHECK(qq_profile_hours>=72),
 ADD CONSTRAINT profile_config_qzone_profile_hours_check CHECK(qzone_profile_hours>=336),
 ADD CONSTRAINT profile_config_post_daily_limit_check CHECK(post_daily_limit BETWEEN 1 AND 1),
 ADD CONSTRAINT profile_config_like_daily_limit_check CHECK(like_daily_limit BETWEEN 1 AND 15),
 ADD CONSTRAINT profile_config_comment_daily_limit_check CHECK(comment_daily_limit BETWEEN 1 AND 5),
 ADD CONSTRAINT profile_config_delay_min_minutes_check CHECK(delay_min_minutes>=5),
 ADD CONSTRAINT profile_config_check CHECK(delay_max_minutes>=delay_min_minutes AND delay_max_minutes<=40);
