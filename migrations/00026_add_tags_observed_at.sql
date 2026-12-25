-- +goose Up
-- Evidence column: when the provider last reported tags for the row. NULL means
-- tags were never observed (legacy rows). Not indexed.
ALTER TABLE aws_instances ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE aws_vpcs ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE aws_subnets ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE aws_security_groups ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE aws_databases ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE aliyun_instances ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE aliyun_vpcs ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE aliyun_vswitches ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE aliyun_security_groups ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE aliyun_databases ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE gcp_instances ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;
ALTER TABLE gcp_databases ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;

-- +goose Down
ALTER TABLE gcp_databases DROP COLUMN tags_observed_at;
ALTER TABLE gcp_instances DROP COLUMN tags_observed_at;
ALTER TABLE aliyun_databases DROP COLUMN tags_observed_at;
ALTER TABLE aliyun_security_groups DROP COLUMN tags_observed_at;
ALTER TABLE aliyun_vswitches DROP COLUMN tags_observed_at;
ALTER TABLE aliyun_vpcs DROP COLUMN tags_observed_at;
ALTER TABLE aliyun_instances DROP COLUMN tags_observed_at;
ALTER TABLE aws_databases DROP COLUMN tags_observed_at;
ALTER TABLE aws_security_groups DROP COLUMN tags_observed_at;
ALTER TABLE aws_subnets DROP COLUMN tags_observed_at;
ALTER TABLE aws_vpcs DROP COLUMN tags_observed_at;
ALTER TABLE aws_instances DROP COLUMN tags_observed_at;
