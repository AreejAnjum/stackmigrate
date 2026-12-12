package mapping

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/AreejAnjum/stackmigrate/internal/catalog"
	"github.com/AreejAnjum/stackmigrate/internal/tfplan"
)

func vpcRule(_ *ctx, r tfplan.Resource) Finding {
	notes := []string{"STACKIT has no VPC object to create here: each AWS subnet becomes a routed stackit_network in the project"}
	if cidr := r.String("cidr_block"); cidr != "" {
		notes = append(notes, "address space "+cidr+" is kept in the subnet prefixes")
	}
	return Finding{Status: Absorbed, Target: "stackit_network (per subnet)", Notes: notes}
}

func routingRule(_ *ctx, r tfplan.Resource) Finding {
	note := "routed STACKIT networks get internet access through the project router, no separate gateway or route table is needed"
	if r.Type == "aws_nat_gateway" {
		note = "outbound traffic from routed STACKIT networks already leaves through the router; use a stackit_public_ip per server only where inbound access is needed"
	}
	return Finding{Status: Absorbed, Target: "project router", Notes: []string{note}}
}

func subnetRule(c *ctx, r tfplan.Resource) Finding {
	label := c.label("stackit_network", r)
	attrs := []attr{a("name", str(name(r, "", label))), a("routed", boolean(true))}
	if cidr := r.String("cidr_block"); cidr != "" {
		attrs = append(attrs, a("ipv4_prefix", str(cidr)))
	}
	c.resource("stackit_network", label, r.Address, nil, attrs...)
	c.remember(r, "stackit_network", label)
	return Finding{Status: Direct, Target: "stackit_network." + label}
}

func securityGroupRule(c *ctx, r tfplan.Resource) Finding {
	label := c.label("stackit_security_group", r)
	attrs := []attr{a("name", str(name(r, "name", label)))}
	if d := r.String("description"); d != "" && d != "Managed by Terraform" {
		attrs = append(attrs, a("description", str(d)))
	}
	c.resource("stackit_security_group", label, r.Address, nil, attrs...)
	c.remember(r, "stackit_security_group", label)
	sg := "stackit_security_group." + label + ".security_group_id"

	n := 0
	var notes []string
	for _, dir := range []string{"ingress", "egress"} {
		for i, rule := range r.List(dir) {
			p := permission{
				protocol:    fmt.Sprint(rule["protocol"]),
				from:        toFloat(rule["from_port"]),
				to:          toFloat(rule["to_port"]),
				cidrs:       stringsOf(rule["cidr_blocks"]),
				ipv6:        stringsOf(rule["ipv6_cidr_blocks"]),
				self:        rule["self"] == true,
				description: fmt.Sprint(orEmpty(rule["description"])),
			}
			if dir == "egress" && p.allTraffic() && len(p.ipv6) == 0 && len(p.cidrs) == 1 && p.cidrs[0] == "0.0.0.0/0" {
				notes = append(notes, "the AWS default allow-all egress rule was not copied; check that the STACKIT group's default egress rules match")
				continue
			}
			if groups := stringsOf(rule["security_groups"]); len(groups) > 0 {
				notes = append(notes, fmt.Sprintf("%s rule %d refers to other security groups by ID; add remote_security_group_id rules by hand", dir, i+1))
			}
			n += c.writePermission(label+"_"+dir, r.Address, sg, dir, p, "stackit_security_group."+label+".security_group_id")
		}
	}
	if n > 0 {
		notes = append(notes, fmt.Sprintf("%d rules generated", n))
	}
	return Finding{Status: Direct, Target: "stackit_security_group." + label, Notes: notes}
}

// permission is one AWS rule in the shape shared by inline rules and the
// standalone rule resources.
type permission struct {
	protocol    string
	from, to    float64
	cidrs, ipv6 []string
	self        bool
	remote      string // STACKIT reference of the source group
	description string
}

func (p permission) allTraffic() bool {
	return p.protocol == "-1" || p.protocol == "all"
}

var protocolNames = map[string]string{"6": "tcp", "17": "udp", "1": "icmp", "58": "ipv6-icmp"}

// writePermission writes one stackit_security_group_rule per source (CIDR,
// group or self) and returns how many it wrote.
func (c *ctx) writePermission(base, source, sgRef, direction string, p permission, selfRef string) int {
	proto := strings.ToLower(p.protocol)
	if n, ok := protocolNames[proto]; ok {
		proto = n
	}
	common := []attr{a("security_group_id", ref(sgRef)), a("direction", str(direction))}
	if p.description != "" {
		common = append(common, a("description", str(p.description)))
	}
	if !p.allTraffic() {
		common = append(common, a("protocol", obj(a("name", str(proto)))))
		switch proto {
		case "icmp", "ipv6-icmp":
			if p.from >= 0 && p.to >= 0 {
				common = append(common, a("icmp_parameters", obj(a("type", num(p.from)), a("code", num(p.to)))))
			}
		default:
			if !(p.from == 0 && p.to == 65535) && !(p.from == 0 && p.to == 0) {
				common = append(common, a("port_range", obj(a("min", num(p.from)), a("max", num(p.to)))))
			}
		}
	}

	// One STACKIT rule per peer: each CIDR, the group itself, a remote group.
	var peers [][]attr
	for _, cidr := range p.cidrs {
		peers = append(peers, []attr{a("ip_range", str(cidr))})
	}
	for _, cidr := range p.ipv6 {
		peers = append(peers, []attr{a("ether_type", str("IPv6")), a("ip_range", str(cidr))})
	}
	if p.self {
		peers = append(peers, []attr{a("remote_security_group_id", ref(selfRef))})
	}
	if p.remote != "" {
		peers = append(peers, []attr{a("remote_security_group_id", ref(p.remote))})
	}
	for _, peer := range peers {
		label := c.unique("stackit_security_group_rule", base)
		attrs := append(append([]attr(nil), common...), peer...)
		c.resource("stackit_security_group_rule", label, source, nil, attrs...)
	}
	return len(peers)
}

// standaloneRule handles aws_security_group_rule and the newer
// aws_vpc_security_group_{ingress,egress}_rule.
func standaloneRule(c *ctx, r tfplan.Resource) Finding {
	groups := c.lookup(r, "security_group_id")
	if len(groups) == 0 {
		return Finding{Status: Manual, Target: "stackit_security_group_rule", Notes: []string{
			"the security group this rule belongs to is not in the plan (or comes from a variable); add the rule to its STACKIT group by hand"}}
	}
	sg := groups[0]
	p := permission{description: r.String("description")}
	direction := "ingress"
	switch r.Type {
	case "aws_security_group_rule":
		direction = r.String("type")
		p.protocol, p.from, p.to = r.String("protocol"), r.Number("from_port"), r.Number("to_port")
		p.cidrs, p.ipv6, p.self = r.Strings("cidr_blocks"), r.Strings("ipv6_cidr_blocks"), r.Bool("self")
		if src := c.lookup(r, "source_security_group_id"); len(src) > 0 {
			p.remote = src[0] + ".security_group_id"
		}
	default:
		if r.Type == "aws_vpc_security_group_egress_rule" {
			direction = "egress"
		}
		p.protocol, p.from, p.to = r.String("ip_protocol"), r.Number("from_port"), r.Number("to_port")
		if v := r.String("cidr_ipv4"); v != "" {
			p.cidrs = []string{v}
		}
		if v := r.String("cidr_ipv6"); v != "" {
			p.ipv6 = []string{v}
		}
		if src := c.lookup(r, "referenced_security_group_id"); len(src) > 0 {
			p.remote = src[0] + ".security_group_id"
		}
	}
	n := c.writePermission(strings.TrimPrefix(sg, "stackit_security_group.")+"_"+r.Name, r.Address, sg+".security_group_id", direction, p, sg+".security_group_id")
	if n == 0 {
		return Finding{Status: Manual, Target: "stackit_security_group_rule", Notes: []string{"the rule's source is not in the plan (prefix list or variable), add it by hand"}}
	}
	return Finding{Status: Direct, Target: sg + " rule"}
}

func keyPairRule(c *ctx, r tfplan.Resource) Finding {
	key := r.String("public_key")
	if key == "" {
		return Finding{Status: Manual, Target: "stackit_key_pair", Notes: []string{"public key not known at plan time, create the key pair by hand"}}
	}
	label := c.label("stackit_key_pair", r)
	c.resource("stackit_key_pair", label, r.Address, nil,
		a("name", str(name(r, "key_name", label))),
		a("public_key", str(key)))
	c.remember(r, "stackit_key_pair", label)
	return Finding{Status: Direct, Target: "stackit_key_pair." + label}
}

func instanceRule(c *ctx, r tfplan.Resource) Finding {
	class := r.String("instance_type")
	size, err := catalog.ParseAWS(class)
	if err != nil {
		return Finding{Status: Manual, Target: "stackit_server", Notes: []string{err.Error()}}
	}
	mt, exact := catalog.Closest(size)
	label := c.label("stackit_server", r)
	notes := []string{fmt.Sprintf("%s (%d vCPU, %g GB) -> %s (%d vCPU, %g GB)", class, size.VCPU, size.RAMGB, mt.Name, mt.VCPU, mt.RAMGB)}
	if !exact {
		notes = append(notes, "no STACKIT type is as large; the largest of the family was used")
	}
	todos := []string{"AMIs do not exist on STACKIT: set var.image_id to a STACKIT image (stackit image list) or import your own"}

	c.variable(Variable{Name: "image_id", Type: "string", Description: "STACKIT image for the servers, see `stackit image list`."})

	// A server needs a network interface to be created.
	var nicRef string
	if nets := c.lookup(r, "subnet_id"); len(nets) > 0 {
		nic := c.unique("stackit_network_interface", label)
		attrs := []attr{a("network_id", ref(nets[0]+".network_id"))}
		if groups := c.lookup(r, "vpc_security_group_ids"); len(groups) > 0 {
			ids := make([]string, len(groups))
			for i, g := range groups {
				ids[i] = g + ".security_group_id"
			}
			attrs = append(attrs, a("security_group_ids", refList(ids)))
		}
		c.resource("stackit_network_interface", nic, r.Address, nil, attrs...)
		nicRef = "stackit_network_interface." + nic + ".network_interface_id"
		c.rememberAs(r, "nic:", nicRef)
	} else {
		todos = append(todos, "the subnet is not in the plan: add a stackit_network_interface and list it in network_interfaces")
	}

	diskGB := 20.0
	if root := r.List("root_block_device"); len(root) > 0 {
		if s := toFloat(root[0]["volume_size"]); s > 0 {
			diskGB = s
		}
	}
	attrs := []attr{
		a("name", str(name(r, "", label))),
		a("machine_type", str(mt.Name)),
		a("availability_zone", str(catalog.Zone(r.String("availability_zone"), c.region))),
		a("boot_volume", obj(
			a("size", num(diskGB)),
			a("source_type", str("image")),
			a("source_id", ref("var.image_id")),
			a("delete_on_termination", boolean(true)),
		)),
	}
	if nicRef != "" {
		attrs = append(attrs, a("network_interfaces", refList([]string{nicRef})))
	}
	if keys := c.lookup(r, "key_name"); len(keys) > 0 {
		attrs = append(attrs, a("keypair_name", ref(keys[0]+".name")))
	}
	if r.String("user_data") != "" || r.String("user_data_base64") != "" {
		todos = append(todos, "the instance has user data; copy the cloud-init script into user_data (the plan only contains its hash)")
	}
	c.resource("stackit_server", label, r.Address, todos, attrs...)
	c.remember(r, "stackit_server", label)
	return Finding{Status: Partial, Target: "stackit_server." + label, Notes: append(notes, todos...)}
}

func volumeRule(c *ctx, r tfplan.Resource) Finding {
	label := c.label("stackit_volume", r)
	attrs := []attr{
		a("name", str(name(r, "", label))),
		a("availability_zone", str(catalog.Zone(r.String("availability_zone"), c.region))),
	}
	if s := r.Number("size"); s > 0 {
		attrs = append(attrs, a("size", num(s)))
	}
	c.resource("stackit_volume", label, r.Address, nil, attrs...)
	c.remember(r, "stackit_volume", label)
	notes := []string{"data is not copied: snapshot the EBS volume, export it and import it, or copy at file level"}
	return Finding{Status: Partial, Target: "stackit_volume." + label, Notes: notes}
}

func volumeAttachmentRule(c *ctx, r tfplan.Resource) Finding {
	servers, volumes := c.lookup(r, "instance_id"), c.lookup(r, "volume_id")
	if len(servers) == 0 || len(volumes) == 0 {
		return Finding{Status: Manual, Target: "stackit_server_volume_attach", Notes: []string{"server or volume not in the plan, attach by hand"}}
	}
	label := c.label("stackit_server_volume_attach", r)
	c.resource("stackit_server_volume_attach", label, r.Address, nil,
		a("server_id", ref(servers[0]+".server_id")),
		a("volume_id", ref(volumes[0]+".volume_id")))
	return Finding{Status: Direct, Target: "stackit_server_volume_attach." + label}
}

func eipRule(c *ctx, r tfplan.Resource) Finding {
	label := c.label("stackit_public_ip", r)
	var attrs []attr
	for _, inst := range r.References("instance") {
		if nic, ok := c.created[refKey(r.Module(), "nic:"+inst)]; ok {
			attrs = append(attrs, a("network_interface_id", ref(nic)))
			break
		}
	}
	c.resource("stackit_public_ip", label, r.Address, nil, attrs...)
	notes := []string{"the address itself changes: update DNS records that point at the old Elastic IP"}
	return Finding{Status: Direct, Target: "stackit_public_ip." + label, Notes: notes}
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

func stringsOf(v any) []string {
	raw, _ := v.([]any)
	var out []string
	for _, x := range raw {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func orEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}
